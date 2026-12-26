package server

import (
	"net/http"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/server/fastlane"
)

const headerGateTicket = fastlane.HeaderGateTicket

func (a *App) maybeIssueLoopbackGateTicket(w http.ResponseWriter, r *http.Request, kr *lattice.KeyRing) {
	if a == nil || a.fastVault == nil {
		return
	}
	auth, hasAuth := CallerAuthFromContext(r.Context())
	if !hasAuth {
		return
	}
	a.fastVault.MaybeIssueTicket(w, r, kr, auth.Authenticated, auth.IsOperator, auth.CallerPubHex)
}

func (a *App) handleFastLoopbackGate(w http.ResponseWriter, r *http.Request) {
	metered := a.verdictStore != nil && a.verdictStore.VerdictPriceSats() > 0
	a.fastVault.ServeFastGate(w, r, fastlane.ServeGateDeps{
		Metered:         metered,
		Mem:             a.mem,
		IsLoopbackHost:  isLoopbackHost,
		WriteCapErr:     writeCapabilityAuthErr,
		PublishAdjEvent: a.publishAdjudicationEvent,
	})
}

func (a *App) handleLawBookSyncRememberBatch(w http.ResponseWriter, r *http.Request) {
	callerIsOperator := true
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth {
		callerIsOperator = auth.IsOperator
	}
	fastlane.ServeSyncRememberBatch(w, r, fastlane.BatchSyncDeps{
		Mem:              a.mem,
		AuthorNLP:        a.getAuthorNLP(),
		CallerIsOperator: callerIsOperator,
		CallerLabel:      CallerLabelFromContext(r.Context()),
		BuildOverview:    a.buildRulesOverview,
	})
}

func (a *App) handleCompanionMemoryProxy(w http.ResponseWriter, r *http.Request) {
	fastlane.ServeCompanionProxy(w, r, fastlane.CompanionProxyDeps{
		NoForwardHeader: headerNoCompanionForward,
		IsLoopbackHost:  isLoopbackHost,
		IsLoopbackURL:   isLoopbackURL,
		ResolveTarget:   a.resolveCompanionMemoryTarget,
	})
}
