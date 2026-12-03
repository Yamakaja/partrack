package handler

import (
	"context"

	"github.com/Yamakaja/partrack/internal/config"
	"github.com/jackc/pgx/v5/pgtype"
)

// SyncLDAPGroupsForTest exposes the LDAP login-time group reconcile to the
// handler_test package (which owns the test database).
func (h *Handler) SyncLDAPGroupsForTest(ctx context.Context, cfg config.LDAPProvider, userID pgtype.UUID, groups []string) error {
	return h.syncLDAPGroups(ctx, cfg, userID, groups)
}
