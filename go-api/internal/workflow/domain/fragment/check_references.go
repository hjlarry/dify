package fragment

import (
	"fmt"
	"slices"
	"strings"
)

func (c *checker) destinations(n *Node) {
	for _, raw := range list(n.Data["items"]) {
		dest := pathParts(obj(raw)["variable_selector"])
		parent := c.nodes[n.Parent]
		if len(dest) != 2 || dest[1] == "" {
			c.add("%s: expected a writable [node, variable] destination.", n.ID)
		} else if dest[0] == "conversation" && c.chat {
			if _, ok := c.conversationTypes[dest[1]]; !ok {
				c.add("%s: assignment target %s is not a declared conversation variable.", n.ID, strings.Join(dest, "."))
			}
		} else if parent == nil || parent.Kind() != "loop" || dest[0] != parent.ID {
			c.add("%s: assignment target %s is not a declared variable of this loop.", n.ID, strings.Join(dest, "."))
		} else if _, ok := c.ports[parent.ID].types[dest[1]]; !ok {
			c.add("%s: assignment target %s is not a declared variable of this loop.", n.ID, strings.Join(dest, "."))
		}
	}
}

func (c *checker) checkAppend(n *Node, path []string, actual string) {
	if len(path) != 2 || actual == "" {
		return
	}
	for _, raw := range list(n.Data["items"]) {
		item := obj(raw)
		if item["operation"] != "append" || item["input_type"] != "variable" || !slices.Equal(pathParts(item["value"]), path) {
			continue
		}
		dest := pathParts(item["variable_selector"])
		if len(dest) != 2 {
			continue
		}
		expected := c.ports[dest[0]].types[dest[1]]
		if dest[0] == "conversation" && c.nodes[dest[0]] == nil {
			expected = c.conversationTypes[dest[1]]
		}
		if expected != "" && expected != "array["+actual+"]" {
			c.add("%s: cannot append %s to %s.", n.ID, actual, expected)
		}
	}
}

func (c *checker) globalReference(id, owner, field string) {
	switch owner {
	case "sys":
		if field == "query" && !c.chat {
			c.add("%s: sys.query requires Chatflow.", id)
		}
	case "conversation":
		if !c.chat {
			c.add("%s: conversation variables require Chatflow.", id)
		} else if _, ok := c.conversationTypes[field]; !ok {
			c.add("%s: unknown conversation variable conversation.%s.", id, field)
		}
	case "env":
		if !c.environmentNames[field] {
			c.add("%s: unknown environment variable env.%s.", id, field)
		}
	}
}

func (c *checker) references(n *Node, above map[string]bool) {
	if n.Kind() == "assigner" {
		c.destinations(n)
	}
	for _, ref := range c.reads(n) {
		if c.full() {
			return
		}
		path := ref.path
		owner, field := path[0], path[1]
		if global(owner) || owner == "rag" {
			c.globalReference(n.ID, owner, field)
			continue
		}
		producer := c.nodes[owner]
		name := strings.Join(path, ".")
		if producer == nil {
			c.add("%s reads missing %s. Replace the reference or clarify.", n.ID, name)
			continue
		}
		collected := n.Kind() == "iteration" && slices.Equal(path, pathParts(n.Data["output_selector"]))
		if collected && producer.Parent != n.ID || !collected && !ref.local && !above[owner] {
			c.add("%s cannot read %s in this scope or path.", n.ID, name)
		}
		p := c.ports[owner]
		if n.Kind() == "assigner" {
			c.checkAppend(n, path, p.types[field])
		}
		local := producer.Kind() == "iteration" && n.Parent == owner && (field == "item" || field == "index")
		closed := len(p.names) > 0 || producer.Kind() == "start" || producer.Kind() == "llm" || producer.Kind() == "code" || container(producer.Kind())
		if _, ok := p.types[field]; !ok && !local && closed {
			available := ""
			if len(p.names) > 0 {
				available = fmt.Sprintf(" Available outputs on %s: %s.", owner, strings.Join(slices.Sorted(slices.Values(p.names)), ", "))
			}
			c.add("%s: unknown output %s.%s", n.ID, name, available)
		}
		if field == "structured_output" && producer.Kind() == "llm" {
			schema := structuredSchema(producer.Data)
			for _, part := range path[2:] {
				schema = obj(schemaProperties(schema)[part])
			}
			if len(schema) == 0 {
				c.add("%s: undeclared structured field %s.", n.ID, name)
			}
		}
		if n.Kind() == "iteration" && slices.Equal(path, pathParts(n.Data["iterator_selector"])) {
			typ := selectorType(*producer, path)
			if typ != "" && typ != "any" && !strings.HasPrefix(typ, "array") {
				c.add("%s: iterator input must be an array.", n.ID)
			}
		}
	}
}
