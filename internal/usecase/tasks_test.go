package usecase_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestCreateForWorkflowNeedsAWorkflow(t *testing.T) {
	t.Parallel()

	s := usecase.NewTaskService(nil, nil)

	task := domain.Task{MissionID: "m", Name: "x", Action: &domain.WebhookTaskAction{URL: "https://example.com"}}
	if _, err := s.CreateForWorkflow(domain.WithActor(context.Background(), "jdoe"), task); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("as a user: %v, want ErrForbidden", err)
	}

	if _, err := s.CreateForWorkflow(context.Background(), task); !errors.Is(err, domain.ErrNoActor) {
		t.Errorf("without an actor: %v, want ErrNoActor", err)
	}

	bad := domain.Task{MissionID: "m", Name: "x", Action: &domain.WebhookTaskAction{URL: "ftp://x"}}
	if _, err := s.CreateForWorkflow(domain.WithActor(context.Background(), usecase.WorkflowActorPrefix+"w"), bad); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("invalid action: %v, want ErrInvalid", err)
	}
}
