// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cond

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/interpreter"
)

// Limits of an expression. They keep a declaration, and so what a kind
// can ask of the engine each time an object is shown, small.
const (
	// MaxExpressionLength is the longest expression, in characters.
	MaxExpressionLength = 1024
	// MaxDepth is how deeply an expression may nest.
	MaxDepth = 32
	// CostLimit is the most an evaluation may cost, in the units of the
	// CEL runtime (about one per operation, more for a list or a regular
	// expression). A condition reads one object's status: a status of a
	// few hundred elements and a loop over it cost a few thousand, so the
	// limit stops a quadratic loop over a large status, never an
	// ordinary expression.
	CostLimit = 100_000
)

// StatusVar is the name of the only variable an expression sees: the
// object's status as the store holds it, without its volatile fields.
const StatusVar = "status"

// Env compiles and evaluates expressions. Its methods are safe for
// concurrent use.
type Env struct {
	env   *cel.Env
	progs sync.Map // expression text -> cel.Program
}

// New returns an Env. seal, if not nil, is what sealed("text") returns:
// the stored form of a sensitive value, so an expression can test a field
// that the store keeps only as a keyed hash against a known text. With a
// nil seal, an expression that calls sealed() compiles but fails when
// evaluated; that is the form used to check declarations, which are never
// evaluated.
//
// The language is CEL as specified, with its standard functions and
// macros and two more, both pure: sealed(text), above, and words(text),
// the list of the text's words (what strings.Fields gives), so that two
// values compare the same whatever the white space between their parts
// ("4\t4\t1\t7" and "4 4 1 7" are the same kernel setting). There is no
// clock, no random numbers, no access to the host, the store or the
// network. An expression sees the variable status and nothing else.
func New(seal func([]byte) string) (*Env, error) {
	sealed := cel.Function("sealed",
		cel.Overload("sealed_string", []*cel.Type{cel.StringType}, cel.StringType,
			cel.UnaryBinding(func(v ref.Val) ref.Val {
				s, ok := v.Value().(string)
				if !ok {
					return types.MaybeNoSuchOverloadErr(v)
				}
				if seal == nil {
					return types.NewErr("sealed(): no store key is available here")
				}
				return types.String(seal([]byte(s)))
			})))
	words := cel.Function("words",
		cel.Overload("words_string", []*cel.Type{cel.StringType}, cel.ListType(cel.StringType),
			cel.UnaryBinding(func(v ref.Val) ref.Val {
				s, ok := v.Value().(string)
				if !ok {
					return types.MaybeNoSuchOverloadErr(v)
				}
				return types.NewStringList(types.DefaultTypeAdapter, strings.Fields(s))
			})))
	env, err := cel.NewEnv(
		cel.Variable(StatusVar, cel.MapType(cel.StringType, cel.DynType)),
		sealed,
		words,
		// A status holds integers (int64) and the JSON decoder's numbers
		// are the same type, but a kind written for a number as a double
		// should still compare with an integer.
		cel.CrossTypeNumericComparisons(true),
		cel.ParserExpressionSizeLimit(MaxExpressionLength),
		cel.ParserRecursionLimit(MaxDepth),
	)
	if err != nil {
		return nil, fmt.Errorf("conditions: build the expression environment: %w", err)
	}
	return &Env{env: env}, nil
}

// Result is what an expression is expected to produce.
type Result int

// The results Check accepts.
const (
	// Bool: a condition's or a note's when.
	Bool Result = iota
	// Text: the expression of a placeholder: a string, a number or a
	// boolean.
	Text
)

// Check compiles an expression, type-checks it, and returns the
// top-level status fields it names (status.live gives "live"), in the
// order they first appear. The error says what is wrong with the expression and
// where; the expression is the declaration's own text, never a value read
// on a host.
func (e *Env) Check(src string, want Result) ([]string, error) {
	if strings.TrimSpace(src) == "" {
		return nil, errors.New("the expression is empty")
	}
	ast, iss := e.env.Compile(src)
	if err := iss.Err(); err != nil {
		return nil, err
	}
	out := ast.OutputType()
	switch want {
	case Bool:
		if !out.IsExactType(cel.BoolType) && !out.IsExactType(cel.DynType) {
			return nil, fmt.Errorf("the expression gives %s, not a bool", out)
		}
	case Text:
		switch {
		case out.IsExactType(cel.StringType), out.IsExactType(cel.IntType), out.IsExactType(cel.UintType),
			out.IsExactType(cel.DoubleType), out.IsExactType(cel.BoolType), out.IsExactType(cel.DynType):
		default:
			return nil, fmt.Errorf("the expression gives %s, which cannot be written in a text", out)
		}
	}
	if _, err := e.program(src); err != nil {
		return nil, err
	}
	return references(ast), nil
}

// references lists the top-level fields of status that the expression
// names, by a field selection (status.live, has(status.live)) or by an
// index with a constant (status["live"]).
func references(ast *cel.Ast) []string {
	var names []string
	add := func(n string) {
		for _, have := range names {
			if have == n {
				return
			}
		}
		names = append(names, n)
	}
	isStatus := func(x celast.Expr) bool {
		return x.Kind() == celast.IdentKind && x.AsIdent() == StatusVar
	}
	celast.PostOrderVisit(ast.NativeRep().Expr(), celast.NewExprVisitor(func(x celast.Expr) {
		switch x.Kind() {
		case celast.SelectKind:
			if s := x.AsSelect(); isStatus(s.Operand()) {
				add(s.FieldName())
			}
		case celast.CallKind:
			c := x.AsCall()
			if c.FunctionName() != "_[_]" || len(c.Args()) != 2 || !isStatus(c.Args()[0]) {
				return
			}
			if idx := c.Args()[1]; idx.Kind() == celast.LiteralKind {
				if s, ok := idx.AsLiteral().Value().(string); ok {
					add(s)
				}
			}
		}
	}))
	return names
}

// program returns the compiled program of an expression, compiling it
// the first time.
func (e *Env) program(src string) (cel.Program, error) {
	if p, ok := e.progs.Load(src); ok {
		prg, _ := p.(cel.Program)
		return prg, nil
	}
	ast, iss := e.env.Compile(src)
	if err := iss.Err(); err != nil {
		return nil, err
	}
	prg, err := e.env.Program(ast,
		cel.CostLimit(CostLimit),
		cel.InterruptCheckFrequency(100),
	)
	if err != nil {
		return nil, fmt.Errorf("plan the expression: %w", err)
	}
	e.progs.Store(src, prg)
	return prg, nil
}

// ErrCost is wrapped by the error of an evaluation that exceeded
// CostLimit.
var ErrCost = errors.New("the expression exceeded its cost limit")

func (e *Env) eval(ctx context.Context, src string, status map[string]any) (ref.Val, error) {
	prg, err := e.program(src)
	if err != nil {
		return nil, err
	}
	if status == nil {
		status = map[string]any{}
	}
	out, _, err := prg.ContextEval(ctx, map[string]any{StatusVar: status})
	if err != nil {
		var cancelled interpreter.EvalCancelledError
		if errors.As(err, &cancelled) && cancelled.Cause == interpreter.CostLimitExceeded {
			return nil, ErrCost
		}
		return nil, err
	}
	return out, nil
}

// Bool evaluates a condition's expression against status. An expression
// that names a field the status lacks fails ("no such key"): guard it
// with has().
func (e *Env) Bool(ctx context.Context, src string, status map[string]any) (bool, error) {
	v, err := e.eval(ctx, src, status)
	if err != nil {
		return false, err
	}
	b, ok := v.Value().(bool)
	if !ok {
		return false, fmt.Errorf("the expression gave %s, not a bool", v.Type().TypeName())
	}
	return b, nil
}

// maxValueLength bounds the text of one placeholder.
const maxValueLength = 200

// text evaluates the expression of a placeholder and writes its value.
func (e *Env) text(ctx context.Context, src string, status map[string]any) (string, error) {
	v, err := e.eval(ctx, src, status)
	if err != nil {
		return "", err
	}
	var s string
	switch x := v.Value().(type) {
	case string:
		s = x
	case int64:
		s = strconv.FormatInt(x, 10)
	case uint64:
		s = strconv.FormatUint(x, 10)
	case float64:
		s = strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		s = strconv.FormatBool(x)
	default:
		return "", fmt.Errorf("the expression gave %s, which cannot be written in a text", v.Type().TypeName())
	}
	return tidy(s), nil
}

// tidy makes a value from a host safe to show on a terminal: control
// characters become spaces and a long value is cut.
func tidy(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == maxValueLength {
			b.WriteString("...")
			break
		}
		if unicode.IsControl(r) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
