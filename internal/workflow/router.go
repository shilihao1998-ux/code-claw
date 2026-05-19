package workflow

import "context"

type Workflow interface {
	Name() string
	Match(prompt string) bool
	Run(ctx context.Context, prompt string) (*Result, error)
}

type Router struct {
	workflows []Workflow
}

func NewRouter(workflows ...Workflow) *Router {
	return &Router{workflows: workflows}
}

func (r *Router) Match(prompt string) Workflow {
	for _, wf := range r.workflows {
		if wf.Match(prompt) {
			return wf
		}
	}
	return nil
}
