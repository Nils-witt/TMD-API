package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

// MaxWorkflowNodes is the most nodes a workflow graph may have.
const MaxWorkflowNodes = 200

// WorkflowGraph is what a workflow does: its nodes, of which exactly one
// is a trigger, and the edges between them. An edge leaves a node at one
// of its ports (see WorkflowNodeCategory.Ports) and enters another; a
// port has at most one edge, and the edges form no cycle. Nodes the
// trigger does not lead to are kept, as drafts, but never run.
type WorkflowGraph struct {
	Nodes []WorkflowGraphNode `json:"nodes"`
	Edges []WorkflowEdge      `json:"edges"`
}

// WorkflowGraphNode is a node of a workflow graph.
type WorkflowGraphNode struct {
	// ID names the node within its graph: letters, digits, '_' and '-'.
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Params are the parameters of the node kind (see WorkflowNodeType).
	Params json.RawMessage `json:"params,omitempty"`
	// Position is where the editor shows the node.
	Position WorkflowPosition `json:"position"`
}

// WorkflowPosition is where the editor shows a node.
type WorkflowPosition struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// WorkflowEdge leads from the port Port of the node From to the node To.
type WorkflowEdge struct {
	From string `json:"from"`
	Port string `json:"port"`
	To   string `json:"to"`
}

// workflowProgram is a validated graph, ready to run.
type workflowProgram struct {
	trigger string
	nodes   map[string]WorkflowNode
	next    map[string]map[string]string // node → port → node
}

// compile validates g and returns it ready to run, with the parameters of
// its nodes in their canonical form, defaults included.
func (g WorkflowGraph) compile() (WorkflowGraph, *workflowProgram, error) {
	if len(g.Nodes) > MaxWorkflowNodes {
		return g, nil, fmt.Errorf("%w: more than %d nodes", ErrInvalidWorkflow, MaxWorkflowNodes)
	}

	p := &workflowProgram{nodes: make(map[string]WorkflowNode, len(g.Nodes)), next: map[string]map[string]string{}}

	nodes, categories, err := p.addNodes(g.Nodes)
	if err != nil {
		return g, nil, err
	}

	out := WorkflowGraph{Nodes: nodes, Edges: slices.Clone(g.Edges)}
	out.Edges = slicesx.NonNil(out.Edges)

	if err := checkTriggerRefs(out, p.nodes[p.trigger].Kind()); err != nil {
		return g, nil, err
	}

	if err := p.addEdges(g.Edges, categories); err != nil {
		return g, nil, err
	}

	if err := p.checkAcyclic(); err != nil {
		return g, nil, err
	}

	return out, p, nil
}

// addNodes decodes nodes into p and returns them with their parameters
// in their canonical form, and the category of each.
func (p *workflowProgram) addNodes(nodes []WorkflowGraphNode) ([]WorkflowGraphNode, map[string]WorkflowNodeCategory, error) {
	out := make([]WorkflowGraphNode, len(nodes))
	categories := make(map[string]WorkflowNodeCategory, len(nodes))

	for i, gn := range nodes {
		if err := ValidateWorkflowNodeID(gn.ID); err != nil {
			return nil, nil, err
		}

		if _, dup := p.nodes[gn.ID]; dup {
			return nil, nil, fmt.Errorf("%w: two nodes are named %q", ErrInvalidWorkflow, gn.ID)
		}

		t, ok := WorkflowNodeTypeOf(gn.Kind)
		if !ok {
			return nil, nil, fmt.Errorf("%w: node %s: unknown kind %q", ErrInvalidWorkflow, gn.ID, gn.Kind)
		}

		n, err := t.decode(gn.Params)
		if err != nil {
			return nil, nil, fmt.Errorf("node %s: %w", gn.ID, err)
		}

		if t.Category == WorkflowCategoryTrigger {
			if p.trigger != "" {
				return nil, nil, fmt.Errorf("%w: more than one trigger", ErrInvalidWorkflow)
			}

			p.trigger = gn.ID
		}

		p.nodes[gn.ID] = n
		categories[gn.ID] = t.Category
		out[i] = gn
		out[i].Params = encodeJSON(n)
	}

	if p.trigger == "" {
		return nil, nil, fmt.Errorf("%w: it needs a trigger", ErrInvalidWorkflow)
	}

	return out, categories, nil
}

// addEdges adds edges, between the nodes of p of categories, to p.
func (p *workflowProgram) addEdges(edges []WorkflowEdge, categories map[string]WorkflowNodeCategory) error {
	for _, e := range edges {
		cat, ok := categories[e.From]

		switch {
		case !ok:
			return fmt.Errorf("%w: edge from unknown node %q", ErrInvalidWorkflow, e.From)
		case !slices.Contains(cat.Ports(), e.Port):
			return fmt.Errorf("%w: node %s has no port %q", ErrInvalidWorkflow, e.From, e.Port)
		case categories[e.To] == "":
			return fmt.Errorf("%w: edge to unknown node %q", ErrInvalidWorkflow, e.To)
		case e.To == p.trigger:
			return fmt.Errorf("%w: no edge may lead to the trigger", ErrInvalidWorkflow)
		}

		ports := p.next[e.From]
		if ports == nil {
			ports = map[string]string{}
			p.next[e.From] = ports
		}

		if _, dup := ports[e.Port]; dup {
			return fmt.Errorf("%w: port %q of node %s has two edges", ErrInvalidWorkflow, e.Port, e.From)
		}

		ports[e.Port] = e.To
	}

	return nil
}

// ValidateWorkflowNodeID returns an error unless id is a valid node ID.
func ValidateWorkflowNodeID(id string) error {
	if len(id) > 64 || !workflowPathPart.MatchString(id) {
		return fmt.Errorf("%w: invalid node ID %q: use 1 to 64 letters, digits, '_' and '-'", ErrInvalidWorkflow, id)
	}

	return nil
}

// checkAcyclic returns an error if the edges form a cycle.
func (p *workflowProgram) checkAcyclic() error {
	const (
		unseen = iota
		visiting
		done
	)

	state := make(map[string]int, len(p.nodes))

	var visit func(id string) error

	visit = func(id string) error {
		switch state[id] {
		case visiting:
			return fmt.Errorf("%w: the edges form a cycle through node %s", ErrInvalidWorkflow, id)
		case done:
			return nil
		}

		state[id] = visiting

		for _, to := range p.next[id] {
			if err := visit(to); err != nil {
				return err
			}
		}

		state[id] = done

		return nil
	}

	for id := range p.nodes {
		if err := visit(id); err != nil {
			return err
		}
	}

	return nil
}

// NewWorkflowGraphNode returns the node id of the given kind with params,
// which must encode as JSON, at the position x, y.
func NewWorkflowGraphNode(id, kind string, params any, x, y float64) WorkflowGraphNode {
	return WorkflowGraphNode{ID: id, Kind: kind, Params: encodeJSON(params), Position: WorkflowPosition{X: x, Y: y}}
}

// checkTriggerRefs returns an error if a node of g refers, by a ref or in
// a template, to a path below "trigger" that its trigger, of the kind
// trigger, does not seed.
func checkTriggerRefs(g WorkflowGraph, trigger string) error {
	t, _ := WorkflowNodeTypeOf(trigger)

	seeded := func(path string) bool {
		return slices.ContainsFunc(t.Seeds, func(seed string) bool {
			return path == seed || strings.HasPrefix(path, seed+".")
		})
	}

	for _, n := range g.Nodes {
		var params any
		if err := json.Unmarshal(n.Params, &params); err != nil {
			continue
		}

		for _, path := range paramPaths(params) {
			if (path == WorkflowContextTrigger || strings.HasPrefix(path, WorkflowContextTrigger+".")) && !seeded(path) {
				return fmt.Errorf("%w: node %s: trigger %s has no %s", ErrInvalidWorkflow, n.ID, trigger, path)
			}
		}
	}

	return nil
}

// paramPaths returns the context paths the parameters v refer to: the
// refs and the paths in templates.
func paramPaths(v any) []string {
	var paths []string

	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if ref, ok := e.(string); ok && k == "ref" {
				paths = append(paths, ref)

				continue
			}

			paths = append(paths, paramPaths(e)...)
		}
	case []any:
		for _, e := range v {
			paths = append(paths, paramPaths(e)...)
		}
	case string:
		for _, m := range workflowTemplatePart.FindAllStringSubmatch(v, -1) {
			paths = append(paths, m[1])
		}
	}

	return paths
}

// encodeJSON encodes v, which must be encodable, as JSON.
func encodeJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("encode %T: %v", v, err))
	}

	return raw
}
