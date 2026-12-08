package web

import (
	"fmt"
	"html/template"
	"maps"
	"reflect"
	"slices"
	"testing"
	"text/template/parse"
)

// TestPageData reads every page's templates, from the layout down
// through each partial they call, and checks that every field they name
// exists on the type it is named on, starting from pageData's type for
// the page. Rendering finds a mistyped field only on the branch it
// takes; this finds it on all of them.
func TestPageData(t *testing.T) {
	t.Parallel()
	funcs := template.FuncMap{}
	maps.Copy(funcs, sharedFuncs)
	maps.Copy(funcs, funcsFor(nil, nil, nil, nil))
	for _, name := range slices.Sorted(maps.Keys(pages)) {
		data, ok := pageData[name]
		if !ok {
			t.Errorf("%s isn't in pageData: add the type of its Data", name)
			continue
		}
		c := &dataCheck{set: pages[name], funcs: funcs, data: data, seen: map[string]bool{}}
		c.template("layout", reflect.TypeFor[*page]())
		for _, e := range c.errs {
			t.Errorf("%s: %s", name, e)
		}
	}
}

// dataCheck follows the static types through one page's templates. A nil
// reflect.Type is one it can't know (a dict, an interface), past which
// nothing is checked.
type dataCheck struct {
	set   *template.Template
	funcs template.FuncMap
	data  reflect.Type // the page's Data; nil for none
	seen  map[string]bool
	tree  *parse.Tree
	errs  []string
}

type dataScope struct {
	dot  reflect.Type
	vars map[string]reflect.Type
}

func (s *dataScope) child(dot reflect.Type) *dataScope {
	return &dataScope{dot: dot, vars: maps.Clone(s.vars)}
}

func (c *dataCheck) errorf(n parse.Node, format string, args ...any) {
	loc, _ := c.tree.ErrorContext(n)
	c.errs = append(c.errs, loc+": "+fmt.Sprintf(format, args...))
}

func (c *dataCheck) template(name string, dot reflect.Type) {
	if dot == nil {
		return
	}
	key := name + " " + dot.String()
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	t := c.set.Lookup(name)
	if t == nil || t.Tree == nil {
		return
	}
	outer := c.tree
	c.tree = t.Tree
	c.walk(t.Tree.Root, &dataScope{dot: dot, vars: map[string]reflect.Type{"$": dot}})
	c.tree = outer
}

func (c *dataCheck) walk(n parse.Node, s *dataScope) {
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, m := range n.Nodes {
			c.walk(m, s)
		}
	case *parse.ActionNode:
		c.pipe(n.Pipe, s, true)
	case *parse.IfNode:
		in := s.child(s.dot)
		c.pipe(n.Pipe, in, true)
		c.walk(n.List, in.child(s.dot))
		c.walk(n.ElseList, in.child(s.dot))
	case *parse.WithNode:
		in := s.child(s.dot)
		t := c.pipe(n.Pipe, in, true)
		c.walk(n.List, in.child(t))
		c.walk(n.ElseList, in.child(s.dot))
	case *parse.RangeNode:
		in := s.child(s.dot)
		key, elem := rangeTypes(c.pipe(n.Pipe, in, false))
		switch len(n.Pipe.Decl) {
		case 1:
			in.vars[n.Pipe.Decl[0].Ident[0]] = elem
		case 2:
			in.vars[n.Pipe.Decl[0].Ident[0]] = key
			in.vars[n.Pipe.Decl[1].Ident[0]] = elem
		}
		c.walk(n.List, in.child(elem))
		c.walk(n.ElseList, in.child(s.dot))
	case *parse.TemplateNode:
		c.template(n.Name, c.pipe(n.Pipe, s, true))
	}
}

// pipe returns the type a pipeline gives, declaring its variables.
func (c *dataCheck) pipe(p *parse.PipeNode, s *dataScope, declare bool) reflect.Type {
	if p == nil {
		return nil
	}
	var t reflect.Type
	for _, cmd := range p.Cmds {
		t = c.command(cmd, s)
	}
	if declare {
		for _, v := range p.Decl {
			s.vars[v.Ident[0]] = t
		}
	}
	return t
}

func (c *dataCheck) command(cmd *parse.CommandNode, s *dataScope) reflect.Type {
	var args []reflect.Type
	for _, a := range cmd.Args[1:] {
		args = append(args, c.arg(a, s))
	}
	id, ok := cmd.Args[0].(*parse.IdentifierNode)
	if !ok {
		return c.arg(cmd.Args[0], s)
	}
	switch id.Ident {
	case "not", "eq", "ne", "lt", "le", "gt", "ge":
		return reflect.TypeFor[bool]()
	case "len":
		return reflect.TypeFor[int]()
	case "print", "printf", "println", "html", "js", "urlquery":
		return reflect.TypeFor[string]()
	case "index":
		t := firstOf(args)
		for range args[min(1, len(args)):] {
			_, t = rangeTypes(t)
		}
		return t
	case "slice":
		return firstOf(args)
	}
	return c.funcResult(id.Ident)
}

func firstOf(ts []reflect.Type) reflect.Type {
	if len(ts) == 0 {
		return nil
	}
	return ts[0]
}

func (c *dataCheck) funcResult(name string) reflect.Type {
	f, ok := c.funcs[name]
	if !ok {
		return nil
	}
	ft := reflect.TypeOf(f)
	if ft.NumOut() == 0 {
		return nil
	}
	return known(ft.Out(0))
}

func (c *dataCheck) arg(n parse.Node, s *dataScope) reflect.Type {
	switch n := n.(type) {
	case *parse.FieldNode:
		return c.fields(n, s.dot, n.Ident)
	case *parse.ChainNode:
		return c.fields(n, c.arg(n.Node, s), n.Field)
	case *parse.VariableNode:
		return c.fields(n, s.vars[n.Ident[0]], n.Ident[1:])
	case *parse.PipeNode:
		return c.pipe(n, s.child(s.dot), true)
	case *parse.DotNode:
		return s.dot
	case *parse.IdentifierNode:
		return c.funcResult(n.Ident)
	case *parse.StringNode:
		return reflect.TypeFor[string]()
	case *parse.BoolNode:
		return reflect.TypeFor[bool]()
	}
	return nil
}

func (c *dataCheck) fields(n parse.Node, t reflect.Type, names []string) reflect.Type {
	for _, name := range names {
		if t = c.field(n, t, name); t == nil {
			return nil
		}
	}
	return t
}

// field is what text/template finds for .name on a value of type t: a
// method, else a struct's field, else a map's entry.
func (c *dataCheck) field(n parse.Node, t reflect.Type, name string) reflect.Type {
	if t == nil {
		return nil
	}
	if t == reflect.TypeFor[*page]() && name == "Data" {
		if c.data == nil {
			c.errorf(n, "the page has no Data")
		}
		return c.data
	}
	for _, mt := range []reflect.Type{t, reflect.PointerTo(t)} {
		if m, ok := mt.MethodByName(name); ok {
			if m.Type.NumOut() == 0 {
				return nil
			}
			return known(m.Type.Out(0))
		}
	}
	base := t
	if base.Kind() == reflect.Pointer {
		base = base.Elem()
	}
	switch base.Kind() {
	case reflect.Struct:
		if f, ok := base.FieldByName(name); ok && f.IsExported() {
			return known(f.Type)
		}
	case reflect.Map:
		if base.Key().Kind() == reflect.String {
			return known(base.Elem())
		}
	case reflect.Interface:
		return nil
	}
	c.errorf(n, "no field %s in %v", name, t)
	return nil
}

// known is t, or nil when t says nothing about what it will hold.
func known(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Interface && t.NumMethod() == 0 {
		return nil
	}
	return t
}

// rangeTypes are the key and element of ranging over t.
func rangeTypes(t reflect.Type) (key, elem reflect.Type) {
	if t == nil {
		return nil, nil
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		return reflect.TypeFor[int](), known(t.Elem())
	case reflect.Map:
		return known(t.Key()), known(t.Elem())
	case reflect.Int:
		return t, t
	}
	return nil, nil
}
