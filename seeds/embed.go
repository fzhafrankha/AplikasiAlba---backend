// Package seeds embeds reference data loaded by `migrate seed`.
package seeds

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

//go:embed countries.json
var countriesJSON []byte

type seedCountry struct {
	Name         string   `json:"name"`
	OfficialName string   `json:"official_name"`
	ISO2         string   `json:"iso2"`
	ISO3         string   `json:"iso3"`
	Currency     *string  `json:"currency"`
	Languages    []string `json:"languages"`
	FlagEmoji    *string  `json:"flag_emoji"`
	FlagURL      string   `json:"flag_url"`
	Timezone     *string  `json:"timezone"`
	CallingCode  *string  `json:"calling_code"`
}

// Countries inserts every ISO 3166 country that is not present yet. Rows edited by admins are
// left untouched, so the seed is safe to re-run on every deploy.
func Countries(ctx context.Context, db *gorm.DB) (int64, error) {
	var list []seedCountry
	if err := json.Unmarshal(countriesJSON, &list); err != nil {
		return 0, err
	}
	rows := make([]map[string]any, 0, len(list))
	for _, c := range list {
		langs, _ := json.Marshal(c.Languages)
		rows = append(rows, map[string]any{
			"id": uuid.NewString(), "name": c.Name, "official_name": c.OfficialName, "iso_code": c.ISO3, "iso2": c.ISO2,
			"currency": c.Currency, "languages": string(langs), "flag_emoji": c.FlagEmoji, "flag_url": c.FlagURL,
			"timezone": c.Timezone, "calling_code": c.CallingCode,
		})
	}
	res := db.WithContext(ctx).Table("countries").Clauses(clause.Insert{Modifier: "IGNORE"}).CreateInBatches(rows, 100)
	if res.Error != nil {
		return 0, fmt.Errorf("seed countries: %w", res.Error)
	}
	return res.RowsAffected, nil
}
