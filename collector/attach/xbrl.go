package attach

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"regexp"
	"strings"
	"unicode"
)

// IsXBRL reports whether a downloaded attachment is an XBRL instance. NSE's RSS feed links many Reg 30
// filings (allotments, agreements, fund raising) to a SEBI XBRL file instead of a PDF (D-100).
func IsXBRL(b []byte) bool {
	head := b
	if len(head) > 4096 {
		head = head[:4096]
	}
	return bytes.Contains(head, []byte("<xbrli:xbrl")) || bytes.Contains(head, []byte("<xbrl "))
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// XBRLToText turns an XBRL instance into "Label: value" lines, one per fact, in document order. Labels are
// the element names split at capitals (NameOfTheCompany -> "Name of the company"); facts in a context other
// than the main one get the context name in brackets, so repeated groups (parties of an agreement, several
// allotments) stay apart. Contexts, units and schema references are skipped. No external program is needed.
func XBRLToText(b []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = false
	var out strings.Builder
	type open struct {
		name, ctx string
		text      strings.Builder
		child     bool
	}
	var stack []*open
	depthSkip := 0 // >0 while inside xbrli:context / xbrli:unit / link:*
	facts := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("xbrl: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depthSkip > 0 || skipElement(t.Name) {
				depthSkip++
				continue
			}
			if len(stack) > 0 {
				stack[len(stack)-1].child = true
			}
			o := &open{name: t.Name.Local}
			for _, a := range t.Attr {
				if a.Name.Local == "contextRef" {
					o.ctx = a.Value
				}
			}
			stack = append(stack, o)
		case xml.CharData:
			if depthSkip == 0 && len(stack) > 0 {
				stack[len(stack)-1].text.Write(t)
			}
		case xml.EndElement:
			if depthSkip > 0 {
				depthSkip--
				continue
			}
			if len(stack) == 0 {
				continue
			}
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if o.ctx == "" || o.child {
				continue
			}
			v := cleanValue(o.text.String())
			if v == "" {
				continue
			}
			out.WriteString(label(o.name))
			if c := contextSuffix(o.ctx); c != "" {
				out.WriteString(" [" + c + "]")
			}
			out.WriteString(": " + v + "\n")
			facts++
		}
	}
	if facts == 0 {
		return "", ErrNoText
	}
	return out.String(), nil
}

func skipElement(n xml.Name) bool {
	switch n.Local {
	case "context", "unit", "schemaRef", "roleRef", "arcroleRef", "footnoteLink":
		return true
	}
	return false
}

// cleanValue unescapes and strips HTML that some filers paste into text facts, and collapses whitespace.
func cleanValue(s string) string {
	s = html.UnescapeString(s)
	s = tagRe.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

// contextSuffix returns "" for the main contexts (MainI, MainD, and similar) and a readable name otherwise:
// "D_PartiesOfTheAgreement1" -> "parties of the agreement 1".
func contextSuffix(ctx string) string {
	if strings.HasPrefix(ctx, "Main") || ctx == "OneD" || ctx == "OneI" {
		return ""
	}
	if i := strings.Index(ctx, "_"); i == 1 {
		ctx = ctx[2:]
	}
	return strings.ToLower(split(ctx))
}

// label splits a CamelCase element name into words, first letter capital, the rest lower case except
// all-capital words (SEBI, ISIN, NSE): "NSESymbol" -> "NSE symbol". Runs of acronyms (SEBILODR) stay joined.
func label(name string) string {
	words := strings.Fields(split(name))
	for i, w := range words {
		if isUpperWord(w) {
			continue
		}
		if i == 0 {
			words[i] = strings.ToUpper(w[:1]) + strings.ToLower(w[1:])
		} else {
			words[i] = strings.ToLower(w)
		}
	}
	return strings.Join(words, " ")
}

func isUpperWord(w string) bool {
	letters := 0
	for _, r := range w {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return letters > 1
}

// split inserts spaces at word boundaries: lower->Upper, letter<->digit, and before the last capital of an
// acronym followed by lower case (SEBILodr -> SEBI Lodr).
func split(s string) string {
	r := []rune(s)
	var b strings.Builder
	for i, c := range r {
		if i > 0 {
			p := r[i-1]
			next := rune(0)
			if i+1 < len(r) {
				next = r[i+1]
			}
			switch {
			case unicode.IsUpper(c) && unicode.IsLower(p),
				unicode.IsDigit(c) && unicode.IsLetter(p),
				unicode.IsLetter(c) && unicode.IsDigit(p),
				unicode.IsUpper(c) && unicode.IsUpper(p) && unicode.IsLower(next):
				b.WriteRune(' ')
			}
		}
		b.WriteRune(c)
	}
	return b.String()
}
