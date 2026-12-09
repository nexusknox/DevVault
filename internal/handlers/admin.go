package handlers

import (
	"net/http"
	"strconv"
)

// AdminUsers lists registered users for administrators.
func (h *Handlers) AdminUsers(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	data, err := h.Admin.ListUsers(r.Context(), page)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	p := h.page(w, r, "Users")
	p.Data = data
	h.Renderer.Render(w, http.StatusOK, "admin_users", p)
}
