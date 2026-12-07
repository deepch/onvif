package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	wsdlNS   = "http://schemas.xmlsoap.org/wsdl/"
	soap12NS = "http://schemas.xmlsoap.org/wsdl/soap12/"
	soap11NS = "http://schemas.xmlsoap.org/wsdl/soap/"
	wsawNS   = "http://www.w3.org/2006/05/addressing/wsdl"
	ttNS     = "http://www.onvif.org/ver10/schema"
)

type catalog struct {
	types      map[string]map[string]*node
	elements   map[string]map[string]*node
	attributes map[string]map[string]*node
	groups     map[string]map[string]*node
	attrGroups map[string]map[string]*node
	messages   map[string]map[string]*message
	// binding key is portType namespace, portType name, operation name.
	bindings map[string][]boundOp
	defs     []*definitions
}

type message struct {
	file  string
	parts []part
}

type part struct {
	name    string
	element string // "ns local" or empty
	typ     string
	node    *node
}

type boundOp struct {
	file       string
	binding    string
	soapAction string
	inputAct   string
}

type definitions struct {
	file     string
	targetNS string
	ports    []*portType
}

type portType struct {
	ns   string
	name string
	file string
	ops  []*op
}

type op struct {
	port     string
	portNS   string
	name     string
	doc      string
	action   string
	inMsg    string
	outMsg   string
	file     string
	node     *node
	kind     string // service or notification
	pkg      string
	fn       string
	reqExpr  string
	respExpr string
}

func newCatalog() *catalog {
	return &catalog{
		types:      map[string]map[string]*node{},
		elements:   map[string]map[string]*node{},
		attributes: map[string]map[string]*node{},
		groups:     map[string]map[string]*node{},
		attrGroups: map[string]map[string]*node{},
		messages:   map[string]map[string]*message{},
		bindings:   map[string][]boundOp{},
	}
}

func (c *catalog) addSchemaTree(root *node) error {
	var walk func(*node) error
	walk = func(n *node) error {
		if n.space == xsNS && n.local == "schema" {
			if err := c.indexSchema(n); err != nil {
				return err
			}
		}
		for _, k := range n.kids {
			if err := walk(k); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root)
}

func (c *catalog) indexSchema(s *node) error {
	ns := s.targetNS
	for _, ch := range s.kids {
		if ch.space != xsNS {
			continue
		}
		name := ch.attr("name")
		if name == "" {
			continue
		}
		var dest map[string]map[string]*node
		switch ch.local {
		case "complexType", "simpleType":
			dest = c.types
		case "element":
			dest = c.elements
		case "attribute":
			dest = c.attributes
		case "group":
			dest = c.groups
		case "attributeGroup":
			dest = c.attrGroups
		default:
			continue
		}
		if dest[ns] == nil {
			dest[ns] = map[string]*node{}
		}
		if prev, ok := dest[ns][name]; ok && prev != ch {
			return fmt.Errorf("duplicate %s %s in %s (%s and %s)", ch.local, name, ns, prev.file, ch.file)
		}
		dest[ns][name] = ch
	}
	return nil
}

func (c *catalog) addWSDL(root *node, file string) error {
	if root.space != wsdlNS || root.local != "definitions" {
		return nil
	}
	def := &definitions{file: file, targetNS: root.attr("targetNamespace")}
	for _, m := range root.children(wsdlNS, "message") {
		msg := &message{file: file}
		for _, p := range m.children(wsdlNS, "part") {
			part := part{name: p.attr("name"), node: p}
			if el := p.attr("element"); el != "" {
				space, local, err := p.resolve(el)
				if err != nil {
					return fmt.Errorf("%s message %s: %w", file, m.attr("name"), err)
				}
				part.element = space + " " + local
			}
			if typ := p.attr("type"); typ != "" {
				space, local, err := p.resolve(typ)
				if err != nil {
					return fmt.Errorf("%s message %s: %w", file, m.attr("name"), err)
				}
				part.typ = space + " " + local
			}
			msg.parts = append(msg.parts, part)
		}
		if c.messages[def.targetNS] == nil {
			c.messages[def.targetNS] = map[string]*message{}
		}
		c.messages[def.targetNS][m.attr("name")] = msg
	}
	for _, pt := range root.children(wsdlNS, "portType") {
		p := &portType{ns: def.targetNS, name: pt.attr("name"), file: file}
		for _, o := range pt.children(wsdlNS, "operation") {
			op := &op{
				port: p.name,
				name: o.attr("name"),
				doc:  docOf(o),
				file: file,
				node: o,
			}
			if in := o.child(wsdlNS, "input"); in != nil {
				op.inMsg = in.attr("message")
				op.action = in.attrNS(wsawNS, "Action")
				if op.inMsg != "" {
					space, local, err := in.resolve(op.inMsg)
					if err != nil {
						return err
					}
					op.inMsg = space + " " + local
				}
			}
			if out := o.child(wsdlNS, "output"); out != nil {
				op.outMsg = out.attr("message")
				if op.outMsg != "" {
					space, local, err := out.resolve(op.outMsg)
					if err != nil {
						return err
					}
					op.outMsg = space + " " + local
				}
			}
			p.ops = append(p.ops, op)
		}
		def.ports = append(def.ports, p)
	}
	for _, b := range root.children(wsdlNS, "binding") {
		typeAttr := b.attr("type")
		space, local, err := b.resolve(typeAttr)
		if err != nil {
			return fmt.Errorf("%s binding %s: %w", file, b.attr("name"), err)
		}
		for _, o := range b.children(wsdlNS, "operation") {
			bo := boundOp{file: file, binding: b.attr("name")}
			sop := childNS(o, soap12NS, "operation")
			if sop == nil {
				sop = childNS(o, soap11NS, "operation")
			}
			if sop != nil {
				bo.soapAction = sop.attr("soapAction")
			}
			if in := o.child(wsdlNS, "input"); in != nil {
				bo.inputAct = in.attrNS(wsawNS, "Action")
			}
			key := space + "\n" + local + "\n" + o.attr("name")
			c.bindings[key] = append(c.bindings[key], bo)
		}
	}
	c.defs = append(c.defs, def)
	return nil
}

func childNS(n *node, space, local string) *node {
	return n.child(space, local)
}

func (c *catalog) lookupType(ns, name string) *node {
	if c.types[ns] == nil {
		return nil
	}
	return c.types[ns][name]
}

func (c *catalog) lookupElement(ns, name string) *node {
	if c.elements[ns] == nil {
		return nil
	}
	return c.elements[ns][name]
}

func qkey(s string) (ns, local string) {
	ns, local, _ = strings.Cut(s, " ")
	return ns, local
}

func rel(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return r
}
