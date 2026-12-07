package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const xsNS = "http://www.w3.org/2001/XMLSchema"

type node struct {
	space    string
	local    string
	attrs    []xml.Attr
	kids     []*node
	text     string
	ns       map[string]string
	targetNS string
	elemForm string
	file     string
}

func parseFile(path string) (*node, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(b) {
		return nil, fmt.Errorf("%s: not utf-8", path)
	}
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.CharsetReader = func(charset string, r io.Reader) (io.Reader, error) {
		return nil, fmt.Errorf("%s: charset %s", path, charset)
	}
	var stack []*node
	var root *node
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &node{
				space: t.Name.Space,
				local: t.Name.Local,
				attrs: append([]xml.Attr(nil), t.Attr...),
				file:  path,
			}
			parentNS := map[string]string{
				"xml": "http://www.w3.org/XML/1998/namespace",
			}
			if len(stack) > 0 {
				for k, v := range stack[len(stack)-1].ns {
					parentNS[k] = v
				}
				n.targetNS = stack[len(stack)-1].targetNS
				n.elemForm = stack[len(stack)-1].elemForm
			}
			for _, a := range t.Attr {
				switch {
				case a.Name.Space == "xmlns" && a.Name.Local != "":
					parentNS[a.Name.Local] = a.Value
				case a.Name.Space == "" && a.Name.Local == "xmlns":
					parentNS[""] = a.Value
				}
			}
			n.ns = parentNS
			if n.space == xsNS && n.local == "schema" {
				n.targetNS = n.attr("targetNamespace")
				form := n.attr("elementFormDefault")
				if form == "" {
					form = "unqualified"
				}
				n.elemForm = form
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.kids = append(p.kids, n)
			} else {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, fmt.Errorf("%s: unexpected end", path)
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			n := stack[len(stack)-1]
			n.text += string(t)
		}
	}
	if root == nil {
		return nil, fmt.Errorf("%s: empty", path)
	}
	return root, nil
}

func (n *node) attr(local string) string {
	for _, a := range n.attrs {
		if a.Name.Local == local && a.Name.Space == "" {
			return a.Value
		}
	}
	for _, a := range n.attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func (n *node) attrNS(space, local string) string {
	for _, a := range n.attrs {
		if a.Name.Local == local && a.Name.Space == space {
			return a.Value
		}
	}
	return ""
}

func (n *node) resolve(qname string) (space, local string, err error) {
	qname = strings.TrimSpace(qname)
	if qname == "" {
		return "", "", fmt.Errorf("empty qname")
	}
	prefix, local, ok := strings.Cut(qname, ":")
	if !ok {
		return n.ns[""], prefix, nil
	}
	uri, found := n.ns[prefix]
	if !found {
		return "", "", fmt.Errorf("%s: prefix %s is not declared", n.file, prefix)
	}
	return uri, local, nil
}

func (n *node) child(space, local string) *node {
	for _, c := range n.kids {
		if c.space == space && c.local == local {
			return c
		}
	}
	return nil
}

func (n *node) children(space, local string) []*node {
	var out []*node
	for _, c := range n.kids {
		if c.space == space && c.local == local {
			out = append(out, c)
		}
	}
	return out
}

func textOf(n *node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*node)
	walk = func(n *node) {
		b.WriteString(n.text)
		for _, c := range n.kids {
			if c.space == n.space && (c.local == "documentation" || c.local == "annotation" || c.local == "appinfo") {
				walk(c)
				continue
			}
			walk(c)
		}
	}
	walk(n)
	return collapse(stripTags(b.String()))
}

func docOf(n *node) string {
	if n == nil {
		return ""
	}
	ann := n.child(xsNS, "annotation")
	if ann == nil {
		return ""
	}
	var parts []string
	for _, d := range ann.children(xsNS, "documentation") {
		s := collapse(stripTags(textOf(d)))
		if s != "" {
			parts = append(parts, s)
		}
	}
	s := strings.Join(parts, " ")
	if len(s) > 160 {
		s = s[:160]
		if i := strings.LastIndexByte(s, ' '); i > 80 {
			s = s[:i]
		}
		s += "..."
	}
	return s
}

func stripTags(s string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			b.WriteString(s)
			break
		}
		b.WriteString(s[:i])
		j := strings.IndexByte(s[i:], '>')
		if j < 0 {
			break
		}
		s = s[i+j+1:]
		b.WriteByte(' ')
	}
	return b.String()
}

func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
