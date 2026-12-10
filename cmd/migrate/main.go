// Command migrate manages the schema and bootstrap data.
//
//	migrate up                    apply pending migrations and seed countries
//	migrate down N                roll back N migrations (manual use only)
//	migrate version               print current schema version
//	migrate seed                  insert missing reference countries
//	migrate create-admin EMAIL NAME   create an admin; password read from ADMIN_PASSWORD
package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/zhafran/trevora-backend/internal/platform/config"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/seeds"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: migrate up|down N|version|seed|create-admin EMAIL NAME")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := logger.New(cfg.Env)
	ctx := context.Background()
	switch args[0] {
	case "up":
		if err := database.Migrate(cfg.DatabaseURL, log); err != nil {
			return err
		}
		return seed(ctx, cfg)
	case "down":
		n := 1
		if len(args) > 1 {
			if n, err = strconv.Atoi(args[1]); err != nil || n < 1 {
				return fmt.Errorf("down needs a positive number")
			}
		}
		return database.MigrateDown(cfg.DatabaseURL, n)
	case "version":
		v, dirty, err := database.MigrateVersion(cfg.DatabaseURL)
		if err != nil {
			return err
		}
		fmt.Printf("version=%d dirty=%v\n", v, dirty)
		return nil
	case "seed":
		return seed(ctx, cfg)
	case "create-admin":
		if len(args) < 3 {
			return fmt.Errorf("usage: migrate create-admin EMAIL NAME (password from ADMIN_PASSWORD)")
		}
		return createAdmin(ctx, cfg, args[1], args[2])
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func seed(ctx context.Context, cfg *config.Config) error {
	db, err := database.Open(cfg.DatabaseURL, logger.New(cfg.Env))
	if err != nil {
		return err
	}
	n, err := seeds.Countries(ctx, db)
	if err != nil {
		return err
	}
	fmt.Printf("countries inserted: %d\n", n)
	return nil
}

// createAdmin bootstraps the first admin as super_admin. Admin accounts never self-register; the
// admin must enrol TOTP on first login.
func createAdmin(ctx context.Context, cfg *config.Config, email, name string) error {
	pw := os.Getenv("ADMIN_PASSWORD")
	if len(pw) < 12 {
		return fmt.Errorf("ADMIN_PASSWORD must be at least 12 characters")
	}
	db, err := database.Open(cfg.DatabaseURL, logger.New(cfg.Env))
	if err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), 12)
	if err != nil {
		return err
	}
	err = db.WithContext(ctx).Exec(
		"INSERT INTO users (id, email, password_hash, role, admin_roles, status, name, preferred_language, email_verified_at) VALUES (?, ?, ?, 'admin', 'super_admin', 'active', ?, 'id', UTC_TIMESTAMP(3))",
		uuid.NewString(), strings.ToLower(strings.TrimSpace(email)), string(hash), name).Error
	if err != nil {
		return err
	}
	fmt.Println("admin created:", email)
	return nil
}
