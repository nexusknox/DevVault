package service

import (
	"context"

	"github.com/nexusknox/devvault/internal/models"
)

// AdminUserStore is the user data the admin area reads.
type AdminUserStore interface {
	List(ctx context.Context, limit, offset int) ([]models.User, error)
	Count(ctx context.Context) (int, error)
}

// AdminService provides platform administration features.
type AdminService struct {
	users AdminUserStore
}

func NewAdminService(users AdminUserStore) *AdminService {
	return &AdminService{users: users}
}

// UserPageSize is the number of users shown per admin page.
const UserPageSize = 25

// UserPage is one page of the admin user list.
type UserPage struct {
	Users      []models.User
	Total      int
	Page       int
	TotalPages int
}

// HasPrev reports whether a previous page exists.
func (p *UserPage) HasPrev() bool { return p.Page > 1 }

// HasNext reports whether a next page exists.
func (p *UserPage) HasNext() bool { return p.Page < p.TotalPages }

// ListUsers returns the requested page (1-based) of users, newest first.
// Out-of-range pages are clamped.
func (s *AdminService) ListUsers(ctx context.Context, page int) (*UserPage, error) {
	total, err := s.users.Count(ctx)
	if err != nil {
		return nil, err
	}
	pages := (total + UserPageSize - 1) / UserPageSize
	if pages < 1 {
		pages = 1
	}
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	users, err := s.users.List(ctx, UserPageSize, (page-1)*UserPageSize)
	if err != nil {
		return nil, err
	}
	return &UserPage{Users: users, Total: total, Page: page, TotalPages: pages}, nil
}
