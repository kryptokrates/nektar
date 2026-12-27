package server

import (
	"net/http"

	"github.com/kryptokrates/nektar/internal/server/rulesstudio"
)

func (a *App) rulesStudioHandler() *rulesstudio.Handler {
	return rulesstudio.New(rulesstudio.Deps{
		Mem:           a.mem,
		WithAuth:      a.withAuth,
		WithOperator:  a.withOperatorAuth,
		BuildOverview: a.buildRulesOverview,
		PublishEvent:  a.publishTopicEvent,
	})
}

func (a *App) registerRulesStudioRoutes(mux *http.ServeMux) {
	a.rulesStudioHandler().Register(mux)
}
