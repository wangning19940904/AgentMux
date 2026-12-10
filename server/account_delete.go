package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/wangning19940904/AgentMux/store"
)

// Deleting an account (administrator). The administrator chooses whether
// what the account owns goes with it or passes to the administrators
// (store/account_delete.go). Like every account change it is applied by the
// account authority, the primary hub, where the devices also connect.
//
//	GET  /api/v1/accounts/data?id=  — what an account owns
//	POST /api/v1/accounts/delete    — delete an account; delete_data deletes what it owns too

func (s *Server) registerAccountDeleteRoutes() {
	s.mux.HandleFunc("GET /api/v1/accounts/data", s.handleAccountData)
	s.mux.HandleFunc("POST /api/v1/accounts/delete", s.handleAccountDelete)
}

func (s *Server) handleAccountData(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccountAdmin(w, r) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	result, err := s.runAccountOp(r.Context(), accountOp{Op: accountOpAccountData, AccountID: id})
	if err != nil {
		writeAccountOpError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result.Data)
}

func (s *Server) handleAccountDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccountAdmin(w, r) {
		return
	}
	var req struct {
		ID         string `json:"id"`
		DeleteData bool   `json:"delete_data"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	if caller := requestPrincipal(r).Account; caller != nil && caller.ID == id {
		writeAccountOpError(w, store.ErrDeleteSelf)
		return
	}
	result, err := s.runAccountOp(r.Context(), accountOp{Op: accountOpDelete, AccountID: id, DeleteData: req.DeleteData})
	if err != nil {
		writeAccountOpError(w, err)
		return
	}
	if s.log != nil && result.Account != nil {
		s.log.Info("account deleted", "login", result.Account.Login, "delete_data", req.DeleteData)
	}
	writeOK(w)
}

// applyAccountDeleteOp is the authority's side of the account-data and
// delete operations.
func (s *Server) applyAccountDeleteOp(ctx context.Context, op accountOp) (accountOpResult, error) {
	id := strings.TrimSpace(op.AccountID)
	if op.Op == accountOpAccountData {
		data, err := s.st.AccountData(ctx, id)
		if err != nil {
			return accountOpResult{}, err
		}
		return accountOpResult{Data: data}, nil
	}
	deleted, err := s.st.DeleteAccount(ctx, id, op.DeleteData)
	if err != nil {
		return accountOpResult{}, err
	}
	if s.devices != nil {
		s.devices.dropRemoved(deleted.RemovedDevices...)
	}
	return accountOpResult{Account: &deleted.Account}, nil
}
