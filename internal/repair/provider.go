package repair

import "context"

type Provider interface {
	Name() string
	Repair(ctx context.Context, req Request) (*Result, error)
}

type Session interface {
	Repair(ctx context.Context, req Request) (*Result, error)
}

type SessionProvider interface {
	NewSession() Session
}

type Request struct {
	ProjectPath string
	Language    string
	TestCommand string
	ErrorLog    string
	Attempt     int
	MaxAttempts int
}

type Result struct {
	Summary string
	Success bool
}
