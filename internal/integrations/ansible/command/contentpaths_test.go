// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/files"
)

// pathsFake holds world-readable files: a plain one, one named like a
// file of secrets, one whose content looks like a secret.
type pathsFake struct{ checkFake }

func (f *pathsFake) GetObjects(_ context.Context, req v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
	st := map[string]any{"type": "file", "mode": "0644"}
	return &v1alpha1.ObjectList{Target: req.Name, Generation: 2, Items: []v1alpha1.ObjectItem{
		{Kind: "File", ID: "/etc/app.conf", Status: st},
		{Kind: "File", ID: "/etc/app/.env", Status: st},
		{Kind: "File", ID: "/etc/app/db.ini", Status: st},
	}}, nil
}

func (f *pathsFake) GetContents(_ context.Context, req v1alpha1.ContentsRequest) (*v1alpha1.Contents, error) {
	out := &v1alpha1.Contents{Target: req.Name, Files: map[string]v1alpha1.FileContent{}}
	for _, p := range req.Paths {
		switch p {
		case "/etc/app/db.ini":
			out.Files[p] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownSecret, SecretRule: files.RuleCredential}
		case "/etc/app/.env":
			// Never asked for: its name is enough.
			out.Files[p] = v1alpha1.FileContent{Data: []byte("A=1\n")}
		default:
			out.Files[p] = v1alpha1.FileContent{Data: []byte("listen 80\n")}
		}
	}
	return out, nil
}

// The files whose content a native run may print leave out those whose
// name or content looks like it holds secrets.
func TestContentPathsLeaveOutSecrets(t *testing.T) {
	a := &app{opts: Options{Stderr: &bytes.Buffer{}, NewClient: func() (client.Interface, error) { return &pathsFake{}, nil }}}
	got := a.contentPathList(context.Background(), []string{"web1"}, map[string]RecordHostResult{"web1": {Recorded: true, Target: "web1"}})
	if diff := cmp.Diff([]string{"/etc/app.conf"}, got); diff != "" {
		t.Errorf("content paths (-want +got):\n%s", diff)
	}
}
