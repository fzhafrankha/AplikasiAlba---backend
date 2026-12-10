package payment

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/database"
)

var ErrBankAccountNotFound = apperr.NotFound("BANK_ACCOUNT_NOT_FOUND", "Rekening tidak ditemukan.")

type BankAccountRequest struct {
	BankName      *string `json:"bank_name" binding:"omitempty,min=2,max=100"`
	AccountNumber *string `json:"account_number" binding:"omitempty,min=4,max=50"`
	AccountHolder *string `json:"account_holder" binding:"omitempty,min=2,max=150"`
	Currency      *string `json:"currency" binding:"omitempty,currency"`
	SwiftCode     *string `json:"swift_code" binding:"omitempty,max=20"`
	Notes         *string `json:"notes" binding:"omitempty,max=255"`
	IsActive      *bool   `json:"is_active"`
	DisplayOrder  *int    `json:"display_order" binding:"omitempty,min=0,max=1000"`
}

func (s *Service) account(ctx context.Context, id string) (*BankAccount, error) {
	var a BankAccount
	if err := s.conn(ctx).First(&a, "id = ?", id).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, ErrBankAccountNotFound
		}
		return nil, apperr.Internal(err)
	}
	return &a, nil
}

// ActiveAccounts lists the accounts a traveller may transfer to for a currency.
func (s *Service) ActiveAccounts(ctx context.Context, currency string) ([]BankAccount, error) {
	out := []BankAccount{}
	err := s.conn(ctx).Where("currency = ? AND is_active = ?", currency, true).Order("display_order, bank_name").Find(&out).Error
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return out, nil
}

func (s *Service) ListAccounts(ctx context.Context) ([]BankAccount, error) {
	out := []BankAccount{}
	if err := s.conn(ctx).Order("currency, display_order, bank_name").Find(&out).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	return out, nil
}

func apply(a *BankAccount, req BankAccountRequest) {
	trim := func(p *string) string { return strings.TrimSpace(*p) }
	if req.BankName != nil {
		a.BankName = trim(req.BankName)
	}
	if req.AccountNumber != nil {
		a.AccountNumber = strings.ReplaceAll(trim(req.AccountNumber), " ", "")
	}
	if req.AccountHolder != nil {
		a.AccountHolder = trim(req.AccountHolder)
	}
	if req.Currency != nil {
		a.Currency = *req.Currency
	}
	if req.SwiftCode != nil {
		a.SwiftCode = req.SwiftCode
	}
	if req.Notes != nil {
		a.Notes = req.Notes
	}
	if req.IsActive != nil {
		a.IsActive = *req.IsActive
	}
	if req.DisplayOrder != nil {
		a.DisplayOrder = *req.DisplayOrder
	}
}

func (s *Service) CreateAccount(ctx context.Context, adminID string, req BankAccountRequest) (*BankAccount, error) {
	if req.BankName == nil || req.AccountNumber == nil || req.AccountHolder == nil || req.Currency == nil {
		return nil, apperr.ErrValidation.WithDetails("bank_name, account_number, account_holder, currency wajib diisi")
	}
	if err := s.settings.EnsureCurrencySupported(ctx, *req.Currency); err != nil {
		return nil, err
	}
	a := &BankAccount{ID: uuid.NewString(), IsActive: true}
	apply(a, req)
	if err := s.conn(ctx).Create(a).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.create_bank_account", TargetType: "bank_account", TargetID: a.ID,
		Metadata: map[string]any{"bank": a.BankName, "currency": a.Currency}})
	return a, nil
}

func (s *Service) UpdateAccount(ctx context.Context, adminID, id string, req BankAccountRequest) (*BankAccount, error) {
	a, err := s.account(ctx, id)
	if err != nil {
		return nil, err
	}
	if req.Currency != nil {
		if err := s.settings.EnsureCurrencySupported(ctx, *req.Currency); err != nil {
			return nil, err
		}
	}
	apply(a, req)
	if err := s.conn(ctx).Save(a).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.update_bank_account", TargetType: "bank_account", TargetID: id})
	return a, nil
}

// DeleteAccount removes an unused account; accounts referenced by payments are deactivated instead.
func (s *Service) DeleteAccount(ctx context.Context, adminID, id string) error {
	a, err := s.account(ctx, id)
	if err != nil {
		return err
	}
	var used int64
	s.conn(ctx).Model(&Payment{}).Where("bank_account_id = ?", id).Count(&used)
	if used > 0 {
		err = s.conn(ctx).Model(a).Update("is_active", false).Error
	} else {
		err = s.conn(ctx).Delete(a).Error
	}
	if err != nil {
		return apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.delete_bank_account", TargetType: "bank_account", TargetID: id,
		Metadata: map[string]any{"deactivated_only": used > 0}})
	return nil
}
