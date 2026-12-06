package e2e

import (
	"database/sql"

	"github.com/theoneandonlyenx/arrgo/internal/auth"
)

func NewMockAuthServices(db *sql.DB) (*auth.UserService, *auth.SessionService) {
	userSvc := auth.NewUserService(db)
	sessionSvc := auth.NewSessionService(db)
	return userSvc, sessionSvc
}
