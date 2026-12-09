package service_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
)

func TestAdminListUsersPaging(t *testing.T) {
	store := testutil.NewMemoryStore()
	users := store.Users()
	ctx := context.Background()
	for i := 0; i < service.UserPageSize+5; i++ {
		users.Create(ctx, &models.User{Username: fmt.Sprintf("user%d", i), Email: fmt.Sprintf("u%d@x.io", i)})
	}
	svc := service.NewAdminService(users)

	p1, err := svc.ListUsers(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(p1.Users) != service.UserPageSize || p1.Total != 30 || p1.TotalPages != 2 || p1.HasPrev() || !p1.HasNext() {
		t.Errorf("page 1: %d users, %+v", len(p1.Users), p1)
	}
	p2, _ := svc.ListUsers(ctx, 99)
	if p2.Page != 2 || len(p2.Users) != 5 || !p2.HasPrev() || p2.HasNext() {
		t.Errorf("clamped page: %+v", p2)
	}
	p0, _ := svc.ListUsers(ctx, -3)
	if p0.Page != 1 {
		t.Errorf("negative page not clamped: %d", p0.Page)
	}
}

func TestAdminListUsersEmpty(t *testing.T) {
	svc := service.NewAdminService(testutil.NewMemoryStore().Users())
	p, err := svc.ListUsers(context.Background(), 1)
	if err != nil || p.TotalPages != 1 || len(p.Users) != 0 {
		t.Errorf("empty list: %+v, %v", p, err)
	}
}
