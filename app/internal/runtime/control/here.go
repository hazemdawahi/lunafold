package control

import (
	"net/http"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// hereRoutes are the questions of purpose "here" (config.md §3). The yes itself goes to the route that does the thing.
func (s *Server) hereRoutes(mux *http.ServeMux) {
	ask := func(do func(w http.ResponseWriter, r *http.Request, a contract.HereAsk)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var a contract.HereAsk
			if s.Here == nil {
				writeError(w, contract.NewError(contract.CodeNotSupported, "nothing can be asked here"))
			} else if readJSON(w, r, &a) {
				do(w, r, a)
			}
		}
	}
	mux.HandleFunc("GET /v1/here", func(w http.ResponseWriter, r *http.Request) {
		out := contract.HereWaits{Waits: []contract.HereText{}}
		if s.Here != nil {
			out.Waits = append(out.Waits, s.Here.HereWaits(r.Context())...)
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /v1/here", ask(func(w http.ResponseWriter, r *http.Request, a contract.HereAsk) {
		text, err := s.Here.AskHere(r.Context(), a)
		reply(w, http.StatusOK, contract.HereQuestion{Text: text}, err)
	}))
	mux.HandleFunc("POST /v1/here/no", ask(func(w http.ResponseWriter, r *http.Request, a contract.HereAsk) {
		noContent(w, s.Here.NoHere(r.Context(), a))
	}))
}
