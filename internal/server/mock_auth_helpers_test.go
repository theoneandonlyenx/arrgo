package server

import (
	"github.com/theoneandonlyenx/arrgo/internal/auth"
)

func NewMockAuthServices() (*auth.UserService, *auth.SessionService) {
	userSvc := auth.NewUserService(nil)
	sessionSvc := auth.NewSessionService(nil)
	return userSvc, sessionSvc
}
