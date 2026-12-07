package domain

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrInvalidWorkflow is returned for a workflow whose graph is not valid. It
// wraps ErrInvalid, so the HTTP layer answers 400.
var ErrInvalidWorkflow = fmt.Errorf("%w: workflow", ErrInvalid)

// Workflow is a no-code rule the API applies on its own: when the trigger of
// its graph happens, it runs the graph's filters and actions (see Run). Names
// are unique case-insensitively among the active workflows.
type Workflow struct {
	ID      string
	Name    string
	Enabled bool
	// Graph is what the workflow does, its node parameters in their
	// canonical form once compiled (see CompileWorkflow).
	Graph WorkflowGraph
	Meta

	program *workflowProgram
}

// CompileWorkflow validates w's graph and readies w to run, replacing the
// graph's node parameters by their canonical form, defaults included.
func CompileWorkflow(w *Workflow) error {
	graph, program, err := w.Graph.compile()
	if err != nil {
		return err
	}

	w.Graph, w.program = graph, program

	return nil
}

// Trigger returns the trigger node of w, nil unless w was compiled.
func (w *Workflow) Trigger() WorkflowTrigger {
	if w.program == nil {
		return nil
	}

	t, _ := w.program.nodes[w.program.trigger].(WorkflowTrigger)

	return t
}

// Matches reports whether w runs for ev: it is enabled and compiled, and its
// trigger matches ev.
func (w *Workflow) Matches(ev WorkflowEvent) bool {
	t := w.Trigger()
	return w.Enabled && t != nil && t.Matches(ev)
}

// WorkflowStep is a node run by a workflow run.
type WorkflowStep struct {
	Node string
	Kind string
	// Port is the port the run left the node at; the run ended there if it
	// has no edge.
	Port string
	// Err is why an action failed, or a filter could not be evaluated.
	Err error
}

// WorkflowRun is the result of a run of a workflow.
type WorkflowRun struct {
	// Steps are the nodes run, in order, the trigger first.
	Steps []WorkflowStep
	// Context is the context as the run left it.
	Context *WorkflowContext
	// Err is why the run stopped before its end: a filter that could not be
	// evaluated, or an action that failed without an edge from its port
	// "error".
	Err error
}

// errNotCompiled is returned by Run for a workflow that was not compiled.
var errNotCompiled = errors.New("workflow is not compiled")

// Run runs w for ev, which its trigger must match (see Matches): from the
// trigger, a filter goes on at its port "true" or "false", an action at its
// port "next" or, if it failed, "error"; the run ends at a port without an
// edge. The output of each action, and its error, are stored in the context
// (see WorkflowContext). now is the time of the run.
func (w *Workflow) Run(ctx context.Context, ev WorkflowEvent, fx WorkflowEffects, now time.Time) WorkflowRun {
	p := w.program
	if p == nil {
		return WorkflowRun{Err: errNotCompiled}
	}

	trigger, _ := p.nodes[p.trigger].(WorkflowTrigger)
	wc := NewWorkflowContext(w, trigger.Seed(ev))
	run := WorkflowRun{Context: wc}

	// The graph is acyclic, so a run visits each node at most once.
	for id, steps := p.trigger, 0; id != "" && steps <= len(p.nodes); steps++ {
		n := p.nodes[id]
		step := WorkflowStep{Node: id, Kind: n.Kind()}

		switch n := n.(type) {
		case WorkflowTrigger:
			step.Port = WorkflowPortNext
		case WorkflowFilter:
			holds, err := n.Evaluate(wc)
			if err != nil {
				step.Err = err
				run.Err = fmt.Errorf("node %s (%s): %w", id, n.Kind(), err)
				run.Steps = append(run.Steps, step)

				return run
			}

			step.Port = WorkflowPortFalse
			if holds {
				step.Port = WorkflowPortTrue
			}
		case WorkflowAction:
			step.Port, step.Err = runAction(ctx, id, n, fx, wc, now)
			if step.Err != nil && p.next[id][WorkflowPortError] == "" {
				run.Err = fmt.Errorf("node %s (%s): %w", id, n.Kind(), step.Err)
				run.Steps = append(run.Steps, step)

				return run
			}
		}

		run.Steps = append(run.Steps, step)
		id = p.next[id][step.Port]
	}

	return run
}

// runAction runs the action a, the node id, storing its output or error in
// wc, and returns the port to go on at.
func runAction(ctx context.Context, id string, a WorkflowAction, fx WorkflowEffects, wc *WorkflowContext, now time.Time) (string, error) {
	stepPath := WorkflowContextSteps + "." + id

	out, err := a.Run(ctx, fx, wc, now)
	if err != nil {
		if setErr := wc.Set(stepPath, map[string]any{"error": err.Error()}); setErr != nil {
			err = errors.Join(err, setErr)
		}

		return WorkflowPortError, err
	}
	// Node IDs and output vars are validated, so this fails only if the
	// context was changed into a shape the paths cannot be set in. The
	// output is then lost for the next nodes, so the step counts as failed.
	if err := wc.Set(stepPath, out); err != nil {
		return WorkflowPortError, fmt.Errorf("storing the output of node %s: %w", id, err)
	}

	if v := a.OutputVar(); v != "" {
		if err := wc.Set(WorkflowContextVars+"."+v, out); err != nil {
			return WorkflowPortError, fmt.Errorf("storing the output of node %s: %w", id, err)
		}
	}

	return WorkflowPortNext, nil
}
