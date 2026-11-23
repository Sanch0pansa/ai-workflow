package sessionstore

import (
	"ai-workflow/internal/agent"
	"ai-workflow/internal/app/agentstage"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/infra/runstore"
)

// LocalFileSessionStoreFactory creates session stores backed by a run snapshot.
type LocalFileSessionStoreFactory struct{ Store *runstore.LocalFileRunStore }

var _ agentstage.SessionProvider = (*LocalFileSessionStoreFactory)(nil)

func (f *LocalFileSessionStoreFactory) SessionStoreForAttempt(attempt run.StageAttempt, provider string) (agent.SessionStore, func(agent.Activity)) {
	active, _ := f.Store.AttemptState(attempt)
	sessions := &LocalFileSessionStore{store: f.Store, active: active, provider: provider}
	return sessions, sessions.registerActivity
}
