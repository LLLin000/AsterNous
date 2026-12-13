package astervizv2

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokNum
	tokIdent
	tokPlus
	tokMinus
	tokMul
	tokDiv
	tokLParen
	tokRParen
	tokComma
	tokGT
	tokLT
	tokGE
	tokLE
	tokEQ
	tokPct
)

type token struct {
	kind tokenKind
	text string
}

func tokenize(src string) ([]token, error) {
	var out []token
	i := 0
	for i < len(src) {
		ch := src[i]
		if unicode.IsSpace(rune(ch)) {
			i++
			continue
		}
		if unicode.IsDigit(rune(ch)) || (ch == '.' && i+1 < len(src) && unicode.IsDigit(rune(src[i+1]))) {
			start := i
			for i < len(src) && (unicode.IsDigit(rune(src[i])) || src[i] == '.') {
				i++
			}
			out = append(out, token{tokNum, src[start:i]})
			continue
		}
		if unicode.IsLetter(rune(ch)) || ch == '_' {
			start := i
			for i < len(src) && (unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i])) || src[i] == '_') {
				i++
			}
			out = append(out, token{tokIdent, src[start:i]})
			continue
		}
		switch ch {
		case '+':
			out = append(out, token{tokPlus, "+"})
		case '-':
			out = append(out, token{tokMinus, "-"})
		case '*':
			out = append(out, token{tokMul, "*"})
		case '/':
			out = append(out, token{tokDiv, "/"})
		case '(':
			out = append(out, token{tokLParen, "("})
		case ')':
			out = append(out, token{tokRParen, ")"})
		case ',':
			out = append(out, token{tokComma, ","})
		case '%':
			out = append(out, token{tokPct, "%"})
		case '>':
			if i+1 < len(src) && src[i+1] == '=' {
				out = append(out, token{tokGE, ">="})
				i++
			} else {
				out = append(out, token{tokGT, ">"})
			}
		case '<':
			if i+1 < len(src) && src[i+1] == '=' {
				out = append(out, token{tokLE, "<="})
				i++
			} else {
				out = append(out, token{tokLT, "<"})
			}
		case '=':
			if i+1 < len(src) && src[i+1] == '=' {
				out = append(out, token{tokEQ, "=="})
				i++
			} else {
				return nil, fmt.Errorf("unexpected '=' at pos %d (use '==')", i)
			}
		default:
			return nil, fmt.Errorf("unexpected char %q at pos %d", ch, i)
		}
		i++
	}
	out = append(out, token{tokEOF, ""})
	return out, nil
}

type parser struct {
	toks []token
	pos  int
	vars map[string]Quantity
}

func (p *parser) peek() token { return p.toks[p.pos] }
func (p *parser) next() token {
	t := p.toks[p.pos]
	p.pos++
	return t
}

// Eval evaluates a Quantity-Aware mathematical or comparison expression.
func Eval(expr string, vars map[string]Quantity) (Quantity, error) {
	toks, err := tokenize(expr)
	if err != nil {
		return Quantity{}, err
	}
	p := &parser{toks: toks, vars: vars}
	q, err := p.parseComparison()
	if err != nil {
		return Quantity{}, err
	}
	if p.peek().kind != tokEOF {
		return Quantity{}, fmt.Errorf("unexpected trailing token %q", p.peek().text)
	}
	return q, nil
}

func (p *parser) parseComparison() (Quantity, error) {
	left, err := p.parseAddSub()
	if err != nil {
		return Quantity{}, err
	}
	switch p.peek().kind {
	case tokGT, tokLT, tokGE, tokLE, tokEQ:
		op := p.next().kind
		right, err := p.parseAddSub()
		if err != nil {
			return Quantity{}, err
		}
		if !left.Dim.Equal(right.Dim) {
			return Quantity{}, fmt.Errorf("cannot compare %s with %s", left.Dim, right.Dim)
		}
		var ok bool
		switch op {
		case tokGT:
			ok = left.Base > right.Base
		case tokLT:
			ok = left.Base < right.Base
		case tokGE:
			ok = left.Base >= right.Base
		case tokLE:
			ok = left.Base <= right.Base
		case tokEQ:
			ok = math.Abs(left.Base-right.Base) < 1e-9
		}
		if ok {
			return Quantity{Base: 1}, nil
		}
		return Quantity{Base: 0}, nil
	}
	return left, nil
}

func (p *parser) parseAddSub() (Quantity, error) {
	left, err := p.parseMulDiv()
	if err != nil {
		return Quantity{}, err
	}
	for p.peek().kind == tokPlus || p.peek().kind == tokMinus {
		op := p.next().kind
		right, err := p.parseMulDiv()
		if err != nil {
			return Quantity{}, err
		}
		if !left.Dim.Equal(right.Dim) {
			return Quantity{}, fmt.Errorf("dimension mismatch: cannot add/subtract %s and %s", left.Dim, right.Dim)
		}
		if op == tokPlus {
			left.Base += right.Base
		} else {
			left.Base -= right.Base
		}
	}
	return left, nil
}

func (p *parser) parseMulDiv() (Quantity, error) {
	left, err := p.parseUnary()
	if err != nil {
		return Quantity{}, err
	}
	for p.peek().kind == tokMul || p.peek().kind == tokDiv {
		op := p.next().kind
		right, err := p.parseUnary()
		if err != nil {
			return Quantity{}, err
		}
		if op == tokMul {
			left = Quantity{Base: left.Base * right.Base, Dim: left.Dim.Add(right.Dim)}
		} else {
			if right.Base == 0 {
				return Quantity{}, fmt.Errorf("division by zero")
			}
			left = Quantity{Base: left.Base / right.Base, Dim: left.Dim.Sub(right.Dim)}
		}
	}
	return left, nil
}

func (p *parser) parseUnary() (Quantity, error) {
	if p.peek().kind == tokMinus {
		p.next()
		q, err := p.parseUnary()
		if err != nil {
			return Quantity{}, err
		}
		q.Base = -q.Base
		return q, nil
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() (Quantity, error) {
	t := p.peek()
	switch t.kind {
	case tokNum:
		p.next()
		val, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return Quantity{}, err
		}
		if p.peek().kind == tokPct {
			p.next()
			return Quantity{Base: val * 0.01}, nil
		}
		// Optional inline unit e.g. `100 uL` or `10 mg/mL`
		if p.peek().kind == tokIdent {
			unit := p.peek().text
			if p.toks[p.pos+1].kind == tokDiv && p.toks[p.pos+2].kind == tokIdent {
				unit = unit + "/" + p.toks[p.pos+2].text
				if _, ok := unitTable[unit]; ok {
					p.next()
					p.next()
					p.next()
					return NewQuantity(val, unit)
				}
			}
			if _, ok := unitTable[unit]; ok {
				p.next()
				return NewQuantity(val, unit)
			}
		}
		return Quantity{Base: val}, nil

	case tokIdent:
		p.next()
		if p.peek().kind == tokLParen {
			return p.parseFunc(strings.ToLower(t.text))
		}
		q, ok := p.vars[t.text]
		if !ok {
			return Quantity{}, fmt.Errorf("unknown variable %q", t.text)
		}
		return q, nil

	case tokLParen:
		p.next()
		q, err := p.parseComparison()
		if err != nil {
			return Quantity{}, err
		}
		if p.peek().kind != tokRParen {
			return Quantity{}, fmt.Errorf("expected ')'")
		}
		p.next()
		return q, nil

	default:
		return Quantity{}, fmt.Errorf("unexpected token %q", t.text)
	}
}

func (p *parser) parseFunc(name string) (Quantity, error) {
	p.next() // '('
	var args []Quantity
	if p.peek().kind != tokRParen {
		for {
			q, err := p.parseComparison()
			if err != nil {
				return Quantity{}, err
			}
			args = append(args, q)
			if p.peek().kind == tokComma {
				p.next()
				continue
			}
			break
		}
	}
	if p.peek().kind != tokRParen {
		return Quantity{}, fmt.Errorf("expected ')' after %s args", name)
	}
	p.next()

	switch name {
	case "ceil":
		if len(args) != 1 || !args[0].Dim.Equal(Dim{}) {
			return Quantity{}, fmt.Errorf("ceil expects 1 dimensionless arg")
		}
		return Quantity{Base: math.Ceil(args[0].Base)}, nil
	case "floor":
		if len(args) != 1 || !args[0].Dim.Equal(Dim{}) {
			return Quantity{}, fmt.Errorf("floor expects 1 dimensionless arg")
		}
		return Quantity{Base: math.Floor(args[0].Base)}, nil
	case "round":
		if len(args) != 1 || !args[0].Dim.Equal(Dim{}) {
			return Quantity{}, fmt.Errorf("round expects 1 dimensionless arg")
		}
		return Quantity{Base: math.Round(args[0].Base)}, nil
	case "min", "max":
		if len(args) != 2 || !args[0].Dim.Equal(args[1].Dim) {
			return Quantity{}, fmt.Errorf("%s expects 2 matching-dimension args", name)
		}
		if name == "min" && args[0].Base < args[1].Base || name == "max" && args[0].Base > args[1].Base {
			return args[0], nil
		}
		return args[1], nil
	default:
		return Quantity{}, fmt.Errorf("unknown function %q", name)
	}
}
