// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"sync"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/ssh"
	"github.com/opafra/lemano/internal/connector/sshconfig"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/engine"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/term"
)

// Options configures a local client. Empty paths take their defaults.
type Options struct {
	// StorePath is the store; empty means LEMANO_STORE, else
	// $XDG_DATA_HOME/lemano/lemano.db.
	StorePath string
	// KeyPath is the key file; empty means $XDG_CONFIG_HOME/lemano/key.
	KeyPath string
	// KnownHostsPath pins host keys; empty means
	// $XDG_CONFIG_HOME/lemano/known_hosts.
	KnownHostsPath string
	// SSHConfig is the ssh configuration file targets' connection
	// settings are resolved from, as ssh -F takes it: a path, or "none"
	// to read no configuration. Empty means LEMANO_SSH_CONFIG, else the
	// files ssh itself reads (~/.ssh/config and the system-wide file).
	SSHConfig string
	// PasswordPrompt and SudoPasswordPrompt ask for the login and the
	// sudo password on the terminal for every target whose file names
	// none, once per target and command.
	PasswordPrompt, SudoPasswordPrompt bool
	// Prompt asks for a password without echo; nil means the
	// controlling terminal.
	Prompt connector.Prompter
	// HelperDir is the folder the credential helpers (the programs
	// lemano-SCHEME) are run from; empty means the folder of the running
	// executable. Helpers are never searched for on PATH.
	HelperDir string
	// EngineVersion is the release version recorded in generations.
	EngineVersion string
	// Logger receives the engine's logs; nil discards them.
	Logger *slog.Logger
	// Getenv reads environment variables; nil means os.Getenv.
	Getenv func(string) string
}

// local is the in-process client.
type local struct {
	opts       Options
	passphrase string
	log        *slog.Logger
	resolver   engine.Resolver
	// secrets serves secret:// references from the store once it is open.
	secrets *lazySecrets

	// Seams for tests; production values are set by NewLocal.
	connect   func(knownHosts string, acceptNew bool) (connector.Connector, error)
	rekeyer   func(knownHosts string) (engine.Rekeyer, error)
	newLocker func(s *store.Store, engineVersion string, log *slog.Logger) engine.Locker

	mu    sync.Mutex
	store *store.Store
	eng   *engine.Engine
}

// NewLocal returns a client that runs the engine in this process. The
// store is opened on first use, not here.
func NewLocal(opts Options) (Interface, error) {
	return newLocal(opts)
}

func newLocal(opts Options) (*local, error) {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	var err error
	if opts.StorePath == "" {
		opts.StorePath = getenv(EnvStore)
	}
	if opts.StorePath == "" {
		if opts.StorePath, err = store.DefaultPath(); err != nil {
			return nil, engine.APIError(err)
		}
	}
	if opts.KeyPath == "" {
		if opts.KeyPath, err = crypto.DefaultKeyPath(); err != nil {
			return nil, engine.APIError(err)
		}
	}
	if opts.KnownHostsPath == "" {
		if opts.KnownHostsPath, err = ssh.DefaultKnownHostsPath(); err != nil {
			return nil, engine.APIError(err)
		}
	}
	if opts.SSHConfig == "" {
		opts.SSHConfig = getenv(EnvSSHConfig)
	}
	resolver, err := newResolver(opts.SSHConfig)
	if err != nil {
		return nil, engine.APIError(err)
	}
	passwords := connector.NewPasswords(serialPrompt(opts.Prompt), nil)
	secrets := &lazySecrets{}
	passwords.Register(connector.SecretStored, connector.StoredPasswords(secrets))
	// A helper can be slow to start: both of a target's passwords come
	// from one run, before the connection's time limits start.
	helpers := credentialHelpers{folder: opts.HelperDir}
	passwords.Register(connector.SecretExternal, helpers.one)
	passwords.RegisterBatch(connector.SecretExternal, helpers.batch)
	l := &local{
		opts:       opts,
		resolver:   resolver,
		secrets:    secrets,
		passphrase: getenv(EnvPassphrase),
		log:        opts.Logger,
		connect: func(knownHosts string, acceptNew bool) (connector.Connector, error) {
			return ssh.New(ssh.Config{KnownHostsPath: knownHosts, AcceptNewHostKey: acceptNew, Passwords: passwords,
				Secrets: ssh.StoredKeys{Provider: secrets}})
		},
		rekeyer: func(knownHosts string) (engine.Rekeyer, error) {
			return ssh.New(ssh.Config{KnownHostsPath: knownHosts, Passwords: passwords, Secrets: ssh.StoredKeys{Provider: secrets}})
		},
		newLocker: newLocker,
	}
	if l.log == nil {
		l.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return l, nil
}

func (l *local) keys() engine.KeyOptions {
	return engine.KeyOptions{KeyPath: l.opts.KeyPath, Passphrase: l.passphrase}
}

// engine opens the store and builds the engine on first use.
func (l *local) engine(ctx context.Context) (*engine.Engine, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.eng != nil {
		return l.eng, nil
	}
	st, err := engine.OpenStore(ctx, l.opts.StorePath, l.keys())
	if errors.Is(err, store.ErrNoStore) {
		return nil, &v1alpha1.Error{
			Reason:  v1alpha1.ReasonNotFound,
			Message: fmt.Sprintf("no store at %s; create one with: lemano init", l.opts.StorePath),
		}
	}
	if err != nil {
		return nil, engine.APIError(err)
	}
	knownHosts := l.opts.KnownHostsPath
	rk, err := l.rekeyer(knownHosts)
	if err != nil {
		_ = st.Close()
		return nil, engine.APIError(err)
	}
	eng, err := engine.New(engine.Config{
		Store:     st,
		Locker:    l.newLocker(st, l.opts.EngineVersion, l.log),
		Connect:   func(acceptNew bool) (connector.Connector, error) { return l.connect(knownHosts, acceptNew) },
		Rekeyer:   rk,
		Resolver:  l.resolver,
		Logger:    l.log,
		Version:   l.opts.EngineVersion,
		Actor:     actor(),
		Via:       "cli",
		WriteStep: writeStep{},
	})
	if err != nil {
		_ = st.Close()
		return nil, engine.APIError(err)
	}
	l.store, l.eng = st, eng
	l.secrets.set(eng.Secrets())
	return eng, nil
}

// lazySecrets serves secret:// references from the store, which opens
// only when the engine is first used.
type lazySecrets struct {
	mu sync.Mutex
	p  connector.SecretProvider
}

func (l *lazySecrets) set(p connector.SecretProvider) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.p = p
}

func (l *lazySecrets) Secret(ctx context.Context, name string) (*connector.Secret, error) {
	l.mu.Lock()
	p := l.p
	l.mu.Unlock()
	if p == nil {
		return nil, errors.New("the store is not open")
	}
	return p.Secret(ctx, name)
}

func (l *local) SetSecret(ctx context.Context, req v1alpha1.SetSecretRequest) (*v1alpha1.SetSecretResponse, error) {
	defer clear(req.Value)
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.SetSecret(ctx, req)
	return resp, apiErr(err)
}

func (l *local) ListSecrets(ctx context.Context) (*v1alpha1.SecretList, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.ListSecrets(ctx)
	return resp, apiErr(err)
}

func (l *local) DeleteSecret(ctx context.Context, req v1alpha1.DeleteSecretRequest) (*v1alpha1.DeleteSecretResponse, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.DeleteSecret(ctx, req)
	return resp, apiErr(err)
}

// serialPrompt asks one question at a time, as targets are read in
// parallel; nil asks on the controlling terminal.
func serialPrompt(prompt connector.Prompter) connector.Prompter {
	if prompt == nil {
		prompt = func(_ context.Context, label string) ([]byte, error) { return term.ReadPassword(label) }
	}
	var mu sync.Mutex
	return func(ctx context.Context, label string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		return prompt(ctx, label)
	}
}

// withPrompts makes the targets that name no password ask for it, when
// the options say so. Every command that loads targets to log in to them
// goes through it; a password is asked for only when a login needs it.
func (l *local) withPrompts(ts []targets.Target) []targets.Target {
	for i := range ts {
		c := &ts[i].Connector
		if l.opts.PasswordPrompt && c.Password == "" {
			c.Password = string(connector.SecretPrompt)
		}
		if l.opts.SudoPasswordPrompt && c.SudoPassword == "" {
			c.SudoPassword = string(connector.SecretPrompt)
		}
	}
	return ts
}

// newResolver returns the resolver of connection settings for config, a
// value of Options.SSHConfig. A relative path is made absolute here, so it
// means the same file whatever directory ssh runs in.
func newResolver(config string) (engine.Resolver, error) {
	opts := sshconfig.Options{ConfigFile: config}
	switch config {
	case "":
	case sshconfig.NoConfig:
		opts.Off = "turned off with --ssh-config none or " + EnvSSHConfig + "=none"
	default:
		abs, err := filepath.Abs(config)
		if err != nil {
			return nil, fmt.Errorf("ssh configuration %s: %w", config, err)
		}
		opts.ConfigFile = abs
	}
	return sshconfig.New(opts), nil
}

// actor names the operating-system user running the client.
func actor() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	if name := os.Getenv("USER"); name != "" {
		return name
	}
	return "unknown"
}

// apiErr returns err as a *v1alpha1.Error, or nil.
func apiErr(err error) error {
	if err == nil {
		return nil
	}
	return engine.APIError(err)
}

func (l *local) Init(ctx context.Context, _ v1alpha1.InitRequest) (*v1alpha1.InitResponse, error) {
	resp, err := engine.Init(ctx, l.opts.StorePath, l.keys())
	if errors.Is(err, store.ErrStoreExists) {
		return nil, &v1alpha1.Error{
			Reason:  v1alpha1.ReasonAlreadyExists,
			Message: fmt.Sprintf("a store already exists at %s; init never replaces one", l.opts.StorePath),
		}
	}
	return resp, apiErr(err)
}

func (l *local) Version(context.Context) (*v1alpha1.VersionInfo, error) {
	v := engine.Version(l.opts.EngineVersion)
	return &v, nil
}

// loadTargets reads target files from path, the current directory when
// it is empty.
func loadTargets(ctx context.Context, path string) ([]targets.Target, error) {
	if path == "" {
		path = "."
	}
	return targets.Load(ctx, path)
}

func (l *local) Discover(ctx context.Context, req v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
	sel, err := targets.ParseSelector(req.Selector)
	if err != nil {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid, Message: err.Error()}
	}
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	loaded, err := loadTargets(ctx, req.Filename)
	if err != nil {
		return nil, apiErr(err)
	}
	resp, err := eng.Discover(ctx, engine.DiscoverInput{
		Targets: l.withPrompts(loaded), Names: req.Names, Selector: sel,
		AcceptNewHostKey: req.AcceptNewHostKey, Parallel: req.Parallel, Run: req.Run,
		FullPackageCheck: req.FullPackageCheck,
	})
	return resp, apiErr(err)
}

func (l *local) Revert(ctx context.Context, req v1alpha1.RevertRequest, prompts RevertPrompter) (*v1alpha1.RevertResponse, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	loaded, err := loadTargets(ctx, req.Filename)
	if err != nil {
		return nil, apiErr(err)
	}
	resp, err := eng.Revert(ctx, engine.RevertInput{Targets: l.withPrompts(loaded), Request: req}, prompts)
	return resp, apiErr(err)
}

func (l *local) GetTargets(ctx context.Context, req v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
	sel, err := targets.ParseSelector(req.Selector)
	if err != nil {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid, Message: err.Error()}
	}
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.GetTargets(ctx, sel)
	return resp, apiErr(err)
}

func (l *local) GetTarget(ctx context.Context, req v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.GetTarget(ctx, req.Name)
	return resp, apiErr(err)
}

func (l *local) History(ctx context.Context, req v1alpha1.HistoryRequest) (*v1alpha1.History, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.History(ctx, req.Name, req.Passes)
	return resp, apiErr(err)
}

func (l *local) Summary(ctx context.Context, req v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) {
	sel, err := targets.ParseSelector(req.Selector)
	if err != nil {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid, Message: err.Error()}
	}
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.Summary(ctx, engine.SummaryInput{Names: req.Names, Selector: sel, Since: req.Since})
	return resp, apiErr(err)
}

func (l *local) Diff(ctx context.Context, req v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	var resp *v1alpha1.Diff
	if req.Baseline {
		resp, err = eng.DiffBaseline(ctx, req.Name, req.To, engine.DiffOptions{Content: req.Content})
	} else {
		resp, err = eng.Diff(ctx, req.Name, req.From, req.To, engine.DiffOptions{Content: req.Content})
	}
	return resp, apiErr(err)
}

func (l *local) Baseline(ctx context.Context, req v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.Baseline(ctx, req)
	return resp, apiErr(err)
}

func (l *local) GetObjects(ctx context.Context, req v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.Objects(ctx, req)
	return resp, apiErr(err)
}

func (l *local) GetObject(ctx context.Context, req v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.Object(ctx, req)
	return resp, apiErr(err)
}

func (l *local) GetState(ctx context.Context, req v1alpha1.StateRequest) (*v1alpha1.StateList, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.State(ctx, req)
	return resp, apiErr(err)
}

func (l *local) GetDeclaration(ctx context.Context, req v1alpha1.DeclarationRequest) (*v1alpha1.Declaration, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.Declaration(ctx, req)
	return resp, apiErr(err)
}

func (l *local) GetContents(ctx context.Context, req v1alpha1.ContentsRequest) (*v1alpha1.Contents, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.Contents(ctx, req)
	return resp, apiErr(err)
}

func (l *local) Verify(ctx context.Context, req v1alpha1.VerifyRequest) (*v1alpha1.VerifyResult, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.Verify(ctx, req.Name)
	return resp, apiErr(err)
}

func (l *local) Unlock(ctx context.Context, req v1alpha1.UnlockRequest) (*v1alpha1.UnlockResponse, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.Unlock(ctx, req.Name)
	return resp, apiErr(err)
}

func (l *local) EndTrial(ctx context.Context, req v1alpha1.EndTrialRequest) (*v1alpha1.EndTrialResponse, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	loaded, err := loadTargets(ctx, req.Filename)
	if err != nil {
		return nil, apiErr(err)
	}
	resp, err := eng.EndTrial(ctx, engine.EndTrialInput{Targets: l.withPrompts(loaded), Request: req})
	return resp, apiErr(err)
}

func (l *local) RekeyTarget(ctx context.Context, req v1alpha1.RekeyRequest) (*v1alpha1.RekeyResponse, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	var t v1alpha1.Target
	if req.Filename != "" {
		loaded, err := loadTargets(ctx, req.Filename)
		if err != nil {
			return nil, apiErr(err)
		}
		found := false
		// Rekey logs in only to the jump hosts, with keys; the prompt
		// options are applied as for every command that may log in.
		for _, lt := range l.withPrompts(loaded) {
			if lt.Name == req.Name {
				t, found = engine.TargetFromFile(lt), true
			}
		}
		if !found {
			return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonNotFound, Target: req.Name,
				Message: fmt.Sprintf("target %s is not in %s", req.Name, req.Filename)}
		}
	} else if t, err = eng.StoredTarget(ctx, req.Name); err != nil {
		return nil, apiErr(err)
	}
	resp, err := eng.RekeyTarget(ctx, t, req.Fingerprint, req.Jump)
	return resp, apiErr(err)
}

func (l *local) ConfirmIdentity(ctx context.Context, req v1alpha1.ConfirmIdentityRequest) (*v1alpha1.ConfirmIdentityResponse, error) {
	eng, err := l.engine(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := eng.ConfirmIdentity(ctx, req.Name)
	return resp, apiErr(err)
}

func (l *local) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.store == nil {
		return nil
	}
	err := l.store.Close()
	l.store, l.eng = nil, nil
	return apiErr(err)
}
