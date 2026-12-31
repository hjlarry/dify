package engine

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// Write is an explicit assignment to one top-level selector. Metadata is
// optional for node outputs, and preserved for updates to existing variables.
type Write struct {
	Selector              Selector
	Value                 Value
	ID, Name, Description string
}

type binding struct {
	value                 Value
	id, name, description string
}

type Change struct {
	key    [2]string
	stored *binding
}

func (c Change) Write() Write {
	if c.stored == nil {
		return Write{}
	}
	return Write{Selector: Selector{c.key[0], c.key[1]}, Value: c.stored.value, ID: c.stored.id, Name: c.stored.name, Description: c.stored.description}
}

type Pool struct {
	mu     sync.RWMutex
	values map[[2]string]*binding
	nodes  map[string]bool
	order  [][2]string
}

func NewPool(nodes ...string) *Pool {
	p := &Pool{values: make(map[[2]string]*binding), nodes: make(map[string]bool, len(nodes))}
	for _, id := range nodes {
		p.nodes[id] = true
	}
	return p
}

// Fork takes a stable frame snapshot. Each binding gets a new identity but
// shares immutable payloads with its parent. No branch observes sibling writes.
func (p *Pool) Fork(nodes ...string) *Pool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	child := &Pool{values: make(map[[2]string]*binding, len(p.values)), nodes: maps.Clone(p.nodes), order: slices.Clone(p.order)}
	for _, id := range nodes {
		child.nodes[id] = true
	}
	for k, v := range p.values {
		item := *v
		child.values[k] = &item
	}
	return child
}

func (p *Pool) Set(path Selector, raw any) error {
	v, err := NewValue(raw)
	if err != nil {
		return err
	}
	_, err = p.Apply(Write{Selector: path, Value: v})
	return err
}

// Apply validates the entire batch before exposing any changes. Repeated
// assignments retain their order and the final value wins.
func (p *Pool) Apply(writes ...Write) ([]Change, error) {
	changes := make([]Change, len(writes))
	for i, w := range writes {
		if len(w.Selector) != 2 {
			return nil, fmt.Errorf("%w: expected 2 elements, got %d", ErrSelector, len(w.Selector))
		}
		if !w.Value.Present() {
			return nil, ErrMissing
		}
		if w.Name == "" {
			w.Name = w.Selector[1]
		}
		if w.ID == "" {
			w.ID = uuid.NewString()
		}
		changes[i] = Change{key: [2]string(w.Selector), stored: &binding{value: w.Value, name: w.Name, id: w.ID, description: w.Description}}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range changes {
		if _, found := p.values[c.key]; !found {
			p.order = append(p.order, c.key)
		}
		p.values[c.key] = c.stored
	}
	return changes, nil
}

// Propagate is called by the dispatcher for explicit assignment events only.
// Iterations may update inherited host variables, loops may also update node
// variables. New, shadowed and superseded bindings must stay in their frame.
func (p *Pool) Propagate(child *Pool, c Change, allowNode bool) bool {
	if child == nil || child == p || c.stored == nil {
		return false
	}
	child.mu.RLock()
	eligible := child.values[c.key] == c.stored && (allowNode || !child.nodes[c.key[0]])
	child.mu.RUnlock()
	if !eligible {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, owned := p.values[c.key]; !owned {
		return false
	}
	p.values[c.key] = c.stored
	return true
}

func (p *Pool) Variable(path Selector) (Write, bool) {
	if len(path) != 2 {
		return Write{}, false
	}
	p.mu.RLock()
	v, found := p.values[[2]string(path)]
	p.mu.RUnlock()
	return Change{[2]string(path), v}.Write(), found
}

func (p *Pool) Get(path Selector) (Value, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.get(path)
}

func (p *Pool) get(path Selector) (Value, bool) {
	if len(path) < 2 {
		return Value{}, false
	}
	stored := p.values[[2]string(path)]
	if stored == nil {
		return Value{}, false
	}
	if len(path) == 2 {
		return stored.value, true
	}
	data, order := stored.value.data, stored.value.order
	if f, ok := data.(File); ok {
		attr, found := f.Attribute(path[2])
		if !found {
			return Value{}, false
		}
		return Value{kind: infer(attr), data: attr}, true
	}
	for _, name := range path[2:] {
		obj, ok := data.(map[string]any)
		if !ok {
			return Value{}, false
		}
		order = order.child(name)
		data, ok = obj[name]
		if !ok {
			return Value{}, false
		}
	}
	return Value{kind: infer(data), data: data, order: order}, true
}

// Require distinguishes a missing binding, explicit null and a wrong type.
func (p *Pool) Require(path Selector, kind Kind) (Value, error) {
	if len(path) < 2 {
		return Value{}, ErrSelector
	}
	v, found := p.Get(path)
	if !found {
		return Value{}, fmt.Errorf("%w: %s", ErrMissing, strings.Join(path, "."))
	}
	if kind != "" && kind != v.kind && (kind != Number || !v.kind.Numeric()) && (kind != ArrayAny || !v.kind.Array()) {
		return Value{}, fmt.Errorf("%w: %s expected %s, got %s", ErrType, strings.Join(path, "."), kind, v.kind)
	}
	return v, nil
}

func (p *Pool) Remove(path Selector) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch len(path) {
	case 0:
		return
	case 1:
		for k := range p.values {
			if k[0] == path[0] {
				delete(p.values, k)
			}
		}
	default:
		delete(p.values, [2]string(path))
	}
	p.order = slices.DeleteFunc(p.order, func(k [2]string) bool { return p.values[k] == nil })
}

func (p *Pool) ByPrefix(prefix string) map[string]any {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := map[string]any{}
	for k, b := range p.values {
		if k[0] == prefix {
			out[k[1]] = b.value.Raw()
		}
	}
	return out
}

func (p *Pool) Flatten(unprefixed string) map[string]any {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[string]any, len(p.values))
	for k, b := range p.values {
		name := k[0] + "." + k[1]
		if k[0] == unprefixed {
			name = k[1]
		}
		out[name] = b.value.Raw()
	}
	return out
}

func (p *Pool) Render(template string) Parts {
	tokens := ParseTemplate(template)
	parts := make(Parts, 0, len(tokens))
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, part := range tokens {
		text := part.Text
		path := part.Selector
		if path != nil {
			text = strings.Join(path, ".")
		} else if strings.Contains(text, ".") {
			path = strings.Split(text, ".")
		}
		if v, found := p.get(path); found {
			parts = append(parts, v)
		} else {
			parts = append(parts, Value{kind: String, data: text})
		}
	}
	return parts
}

// Entries returns canonical selector order for snapshot comparisons.
func (p *Pool) Entries() []Write {
	out := p.OrderedEntries()
	slices.SortFunc(out, func(a, b Write) int { return slices.Compare(a.Selector, b.Selector) })
	return out
}

// OrderedEntries follows assignment order. Updating a value in place
// preserves its position in the inputs of a Start node.
func (p *Pool) OrderedEntries() []Write {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]Write, 0, len(p.order))
	for _, k := range p.order {
		out = append(out, Change{k, p.values[k]}.Write())
	}
	return out
}
