// Package flow reads and evaluates the conditions a pipeline step can run on.
//
// A condition compares strings and combines the comparisons. It calls
// nothing and reads nothing but the run's own state: the outputs and outcomes
// of earlier steps, and the job's inputs.
//
//	expression := or
//	or         := and ( "||" and )*
//	and        := not ( "&&" not )*
//	not        := "!" not | compare
//	compare    := value ( ( "==" | "!=" ) value )?
//	value      := "(" expression ")" | string | "true" | "false" | reference
//	string     := '...'   ('' is a quote inside one)
//	reference  := steps.<step>.outputs.<name> | steps.<step>.outcome | inputs.<name>
package flow

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// MaxConditionBytes is the longest condition a step may have.
const MaxConditionBytes = 1024

// Step outcomes a condition can compare against.
const (
	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
	OutcomeSkipped = "skipped"
)

var (
	stepName   = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	outputName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// ValidOutputName reports whether name may name a step output.
func ValidOutputName(name string) bool { return outputName.MatchString(name) }

// Reference is one value a condition reads from the run.
type Reference struct {
	// Kind is "output", "outcome" or "input".
	Kind string
	// Step names the step, for an output or an outcome.
	Step string
	// Name names the output or the input.
	Name string
}

func (r Reference) String() string {
	switch r.Kind {
	case "output":
		return "steps." + r.Step + ".outputs." + r.Name
	case "outcome":
		return "steps." + r.Step + ".outcome"
	default:
		return "inputs." + r.Name
	}
}

// State is what a condition reads: the steps that have run so far, and the
// job's inputs.
type State struct {
	Steps  map[string]StepState
	Inputs map[string]string
}

// StepState is one step's outcome and the outputs it wrote.
type StepState struct {
	Outcome string            `json:"outcome"`
	Outputs map[string]string `json:"outputs,omitempty"`
}

// Condition is a parsed condition.
type Condition struct {
	source string
	root   node
}

// String is the condition as it was written.
func (c *Condition) String() string { return c.source }

// References lists every value the condition reads, in the order written.
func (c *Condition) References() []Reference {
	var refs []Reference
	c.root.visit(func(n node) {
		if ref, ok := n.(refNode); ok {
			refs = append(refs, ref.ref)
		}
	})
	return refs
}

// Eval reports whether the condition holds for state.
func (c *Condition) Eval(state State) bool {
	return truthy(c.root.eval(state))
}

// Parse reads a condition.
func Parse(source string) (*Condition, error) {
	if len(source) > MaxConditionBytes {
		return nil, fmt.Errorf("condition is longer than %d bytes", MaxConditionBytes)
	}
	if !utf8.ValidString(source) || strings.ContainsRune(source, 0) {
		return nil, errors.New("condition must be valid UTF-8 without NUL bytes")
	}
	tokens, err := lex(source)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	if p.peek().kind == tokenEnd {
		return nil, errors.New("condition is empty")
	}
	root, err := p.or()
	if err != nil {
		return nil, err
	}
	if next := p.peek(); next.kind != tokenEnd {
		return nil, fmt.Errorf("unexpected %s at column %d", next.describe(), next.column)
	}
	return &Condition{source: source, root: root}, nil
}

func truthy(value string) bool { return value != "" && value != "false" }

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

type node interface {
	eval(State) string
	visit(func(node))
}

type literalNode struct{ value string }

func (n literalNode) eval(State) string    { return n.value }
func (n literalNode) visit(see func(node)) { see(n) }

type refNode struct{ ref Reference }

func (n refNode) eval(state State) string {
	switch n.ref.Kind {
	case "input":
		return state.Inputs[n.ref.Name]
	case "outcome":
		return state.Steps[n.ref.Step].Outcome
	default:
		return state.Steps[n.ref.Step].Outputs[n.ref.Name]
	}
}
func (n refNode) visit(see func(node)) { see(n) }

type notNode struct{ operand node }

func (n notNode) eval(state State) string { return boolString(!truthy(n.operand.eval(state))) }
func (n notNode) visit(see func(node))    { see(n); n.operand.visit(see) }

type binaryNode struct {
	op          string
	left, right node
}

func (n binaryNode) eval(state State) string {
	switch n.op {
	case "&&":
		return boolString(truthy(n.left.eval(state)) && truthy(n.right.eval(state)))
	case "||":
		return boolString(truthy(n.left.eval(state)) || truthy(n.right.eval(state)))
	case "==":
		return boolString(n.left.eval(state) == n.right.eval(state))
	default:
		return boolString(n.left.eval(state) != n.right.eval(state))
	}
}

func (n binaryNode) visit(see func(node)) {
	see(n)
	n.left.visit(see)
	n.right.visit(see)
}

type tokenKind int

const (
	tokenEnd tokenKind = iota
	tokenString
	tokenWord
	tokenOp
	tokenOpen
	tokenClose
)

type token struct {
	kind   tokenKind
	text   string
	column int
}

func (t token) describe() string {
	switch t.kind {
	case tokenEnd:
		return "end of condition"
	case tokenString:
		return "string"
	default:
		return fmt.Sprintf("%q", t.text)
	}
}

func lex(source string) ([]token, error) {
	var tokens []token
	for i := 0; i < len(source); {
		c := source[i]
		column := i + 1
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '(':
			tokens = append(tokens, token{tokenOpen, "(", column})
			i++
		case c == ')':
			tokens = append(tokens, token{tokenClose, ")", column})
			i++
		case c == '\'':
			var b strings.Builder
			i++
			closed := false
			for i < len(source) {
				if source[i] == '\'' {
					if i+1 < len(source) && source[i+1] == '\'' {
						b.WriteByte('\'')
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				b.WriteByte(source[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("string at column %d has no closing quote", column)
			}
			tokens = append(tokens, token{tokenString, b.String(), column})
		case strings.HasPrefix(source[i:], "=="), strings.HasPrefix(source[i:], "!="),
			strings.HasPrefix(source[i:], "&&"), strings.HasPrefix(source[i:], "||"):
			tokens = append(tokens, token{tokenOp, source[i : i+2], column})
			i += 2
		case c == '!':
			tokens = append(tokens, token{tokenOp, "!", column})
			i++
		case isWordByte(c):
			start := i
			for i < len(source) && (isWordByte(source[i]) || source[i] == '.') {
				i++
			}
			tokens = append(tokens, token{tokenWord, source[start:i], column})
		case c == '"':
			return nil, fmt.Errorf("use single quotes for strings (column %d)", column)
		case c == '=':
			return nil, fmt.Errorf("use == to compare (column %d)", column)
		default:
			return nil, fmt.Errorf("unexpected %q at column %d", rune(c), column)
		}
	}
	return append(tokens, token{kind: tokenEnd, column: len(source) + 1}), nil
}

func isWordByte(c byte) bool {
	return c == '_' || c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

type parser struct {
	tokens []token
	at     int
}

func (p *parser) peek() token { return p.tokens[p.at] }

func (p *parser) next() token {
	t := p.tokens[p.at]
	if t.kind != tokenEnd {
		p.at++
	}
	return t
}

func (p *parser) or() (node, error) {
	left, err := p.and()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokenOp && p.peek().text == "||" {
		p.next()
		right, err := p.and()
		if err != nil {
			return nil, err
		}
		left = binaryNode{op: "||", left: left, right: right}
	}
	return left, nil
}

func (p *parser) and() (node, error) {
	left, err := p.not()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokenOp && p.peek().text == "&&" {
		p.next()
		right, err := p.not()
		if err != nil {
			return nil, err
		}
		left = binaryNode{op: "&&", left: left, right: right}
	}
	return left, nil
}

func (p *parser) not() (node, error) {
	if p.peek().kind == tokenOp && p.peek().text == "!" {
		p.next()
		operand, err := p.not()
		if err != nil {
			return nil, err
		}
		return notNode{operand: operand}, nil
	}
	return p.compare()
}

func (p *parser) compare() (node, error) {
	left, err := p.value()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind == tokenOp && (t.text == "==" || t.text == "!=") {
		p.next()
		right, err := p.value()
		if err != nil {
			return nil, err
		}
		if t := p.peek(); t.kind == tokenOp && (t.text == "==" || t.text == "!=") {
			return nil, fmt.Errorf("comparisons cannot be chained (column %d); use && or parentheses", t.column)
		}
		return binaryNode{op: t.text, left: left, right: right}, nil
	}
	return left, nil
}

func (p *parser) value() (node, error) {
	t := p.next()
	switch t.kind {
	case tokenOpen:
		inner, err := p.or()
		if err != nil {
			return nil, err
		}
		if closing := p.next(); closing.kind != tokenClose {
			return nil, fmt.Errorf("expected ) at column %d, found %s", closing.column, closing.describe())
		}
		return inner, nil
	case tokenString:
		return literalNode{value: t.text}, nil
	case tokenWord:
		if t.text == "true" || t.text == "false" {
			return literalNode{value: t.text}, nil
		}
		ref, err := parseReference(t.text)
		if err != nil {
			return nil, fmt.Errorf("column %d: %w", t.column, err)
		}
		return refNode{ref: ref}, nil
	default:
		return nil, fmt.Errorf("expected a value at column %d, found %s", t.column, t.describe())
	}
}

func parseReference(text string) (Reference, error) {
	parts := strings.Split(text, ".")
	switch {
	case parts[0] == "inputs" && len(parts) == 2 && outputName.MatchString(parts[1]):
		return Reference{Kind: "input", Name: parts[1]}, nil
	case parts[0] == "steps" && len(parts) == 3 && parts[2] == "outcome" && stepName.MatchString(parts[1]):
		return Reference{Kind: "outcome", Step: parts[1]}, nil
	case parts[0] == "steps" && len(parts) == 4 && parts[2] == "outputs" && stepName.MatchString(parts[1]) && outputName.MatchString(parts[3]):
		return Reference{Kind: "output", Step: parts[1], Name: parts[3]}, nil
	}
	return Reference{}, fmt.Errorf("unknown value %q: use steps.<step>.outputs.<name>, steps.<step>.outcome, inputs.<name>, true, false or a 'string'", text)
}

// RenameSteps rewrites the steps a condition names: rename gives a step's new
// name, or "" to keep it. The rest of the condition is kept as written. It is
// how a block's steps, renamed where a pipeline uses the block, still read
// each other.
func RenameSteps(source string, rename func(step string) string) (string, error) {
	if _, err := Parse(source); err != nil {
		return "", err
	}
	tokens, err := lex(source)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	last := 0
	for _, t := range tokens {
		if t.kind != tokenWord || !strings.HasPrefix(t.text, "steps.") {
			continue
		}
		ref, err := parseReference(t.text)
		if err != nil {
			return "", err
		}
		renamed := rename(ref.Step)
		if renamed == "" || renamed == ref.Step {
			continue
		}
		// A word token is the source's own bytes, from its column on.
		start := t.column - 1 + len("steps.")
		b.WriteString(source[last:start])
		b.WriteString(renamed)
		last = start + len(ref.Step)
	}
	b.WriteString(source[last:])
	return b.String(), nil
}
