// Hachi patch (not upstream): LinkedIn's login page writes window.__como_rehydration__ as an array of
// JSON strings on some page loads and as an array of single-quoted JavaScript strings on others
// (seen 2026-11-21: about 7 loads in 10). encoding/json reads only the first form, so the second
// failed every password sign-in with unsupported_bootstrap.

package linkedingo

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// parseRehydrationChunks reads `[ "a", 'b', ... ]` (an optional trailing `;` allowed) into its strings.
func parseRehydrationChunks(text string) ([]string, error) {
	var chunks []string
	decoder := json.NewDecoder(strings.NewReader(text))
	if decoder.Decode(&chunks) == nil {
		return chunks, nil
	}
	return parseJSStringArray(text)
}

func parseJSStringArray(text string) ([]string, error) {
	p := jsParser{s: text}
	p.space()
	if !p.eat('[') {
		return nil, errors.New("rehydration: not an array")
	}
	chunks := []string{}
	p.space()
	if p.eat(']') {
		return chunks, p.end()
	}
	for {
		p.space()
		str, err := p.str()
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, str)
		p.space()
		if p.eat(',') {
			p.space()
			if p.eat(']') { // trailing comma
				return chunks, p.end()
			}
			continue
		}
		if p.eat(']') {
			return chunks, p.end()
		}
		return nil, errors.New("rehydration: expected , or ]")
	}
}

type jsParser struct {
	s string
	i int
}

func (p *jsParser) space() {
	for p.i < len(p.s) && strings.IndexByte(" \t\r\n", p.s[p.i]) >= 0 {
		p.i++
	}
}

func (p *jsParser) eat(c byte) bool {
	if p.i < len(p.s) && p.s[p.i] == c {
		p.i++
		return true
	}
	return false
}

func (p *jsParser) end() error {
	p.space()
	p.eat(';')
	p.space()
	if p.i != len(p.s) {
		return errors.New("rehydration: text after the array")
	}
	return nil
}

func (p *jsParser) hex(n int) (rune, error) {
	if p.i+n > len(p.s) {
		return 0, errors.New("rehydration: short escape")
	}
	v, err := strconv.ParseUint(p.s[p.i:p.i+n], 16, 32)
	if err != nil {
		return 0, errors.New("rehydration: bad escape")
	}
	p.i += n
	return rune(v), nil
}

// str reads one JavaScript string literal ('...' or "...") with its escapes.
func (p *jsParser) str() (string, error) {
	if p.i >= len(p.s) || (p.s[p.i] != '\'' && p.s[p.i] != '"') {
		return "", errors.New("rehydration: expected a string")
	}
	quote := p.s[p.i]
	p.i++
	var b strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == quote:
			p.i++
			return b.String(), nil
		case c == '\n' || c == '\r':
			return "", errors.New("rehydration: line break in a string")
		case c != '\\':
			b.WriteByte(c)
			p.i++
			continue
		}
		p.i++ // the backslash
		if p.i >= len(p.s) {
			break
		}
		e := p.s[p.i]
		p.i++
		switch e {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'v':
			b.WriteByte('\v')
		case '0':
			if p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
				return "", errors.New("rehydration: octal escape")
			}
			b.WriteByte(0)
		case 'x':
			r, err := p.hex(2)
			if err != nil {
				return "", err
			}
			b.WriteRune(r)
		case 'u':
			var r rune
			var err error
			if p.eat('{') {
				end := strings.IndexByte(p.s[p.i:], '}')
				if end < 1 || end > 6 {
					return "", errors.New("rehydration: bad escape")
				}
				r, err = p.hex(end)
				p.i++ // }
			} else {
				r, err = p.hex(4)
				// A surrogate pair written as two \u escapes.
				if err == nil && r >= 0xD800 && r < 0xDC00 && strings.HasPrefix(p.s[p.i:], `\u`) {
					save := p.i
					p.i += 2
					if lo, err2 := p.hex(4); err2 == nil && lo >= 0xDC00 && lo < 0xE000 {
						r = (r-0xD800)<<10 + (lo - 0xDC00) + 0x10000
					} else {
						p.i = save
					}
				}
			}
			if err != nil {
				return "", err
			}
			if !utf8.ValidRune(r) {
				r = utf8.RuneError
			}
			b.WriteRune(r)
		case '\r':
			p.eat('\n') // a line continuation
		case '\n':
			// a line continuation
		default:
			// \' \" \\ \/ and any other character stand for themselves.
			b.WriteByte(e)
		}
	}
	return "", errors.New("rehydration: unterminated string")
}
