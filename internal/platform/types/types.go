// Package types holds column/JSON types shared by models: calendar dates, times of day, JSON lists
// and MySQL SET values.
package types

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Date is a calendar date (MySQL DATE) serialized as "YYYY-MM-DD".
type Date struct{ time.Time }

func NewDate(t time.Time) Date {
	return Date{time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)}
}

func ParseDate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	return Date{t}, err
}

func MustDate(s string) Date {
	d, err := ParseDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

func (d Date) String() string { return d.Format(time.DateOnly) }

func (d Date) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

func (d *Date) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return err
	}
	d.Time = t
	return nil
}

func (d Date) Value() (driver.Value, error) { return d.String(), nil }

func (d *Date) Scan(v any) error {
	switch x := v.(type) {
	case time.Time:
		d.Time = NewDate(x).Time
	case []byte:
		return d.parse(string(x))
	case string:
		return d.parse(x)
	default:
		return fmt.Errorf("cannot scan %T into Date", v)
	}
	return nil
}

func (d *Date) parse(s string) error {
	t, err := time.Parse(time.DateOnly, s[:min(len(s), 10)])
	d.Time = t
	return err
}

func (d Date) AddDays(n int) Date { return Date{d.AddDate(0, 0, n)} }

// TimeOfDay is a MySQL TIME limited to HH:MM, serialized as "HH:MM".
type TimeOfDay struct{ Minutes int }

func ParseTimeOfDay(s string) (TimeOfDay, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		t, err = time.Parse("15:04:05", s)
	}
	if err != nil {
		return TimeOfDay{}, err
	}
	return TimeOfDay{Minutes: t.Hour()*60 + t.Minute()}, nil
}

func (t TimeOfDay) String() string { return fmt.Sprintf("%02d:%02d", t.Minutes/60, t.Minutes%60) }

func (t TimeOfDay) Hour() int { return t.Minutes / 60 }

func (t TimeOfDay) MarshalJSON() ([]byte, error) { return json.Marshal(t.String()) }

func (t *TimeOfDay) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := ParseTimeOfDay(s)
	*t = v
	return err
}

func (t TimeOfDay) Value() (driver.Value, error) { return t.String() + ":00", nil }

func (t *TimeOfDay) Scan(v any) error {
	var s string
	switch x := v.(type) {
	case []byte:
		s = string(x)
	case string:
		s = x
	default:
		return fmt.Errorf("cannot scan %T into TimeOfDay", v)
	}
	parsed, err := ParseTimeOfDay(s)
	*t = parsed
	return err
}

// JSON stores any JSON-serializable value in a JSON column.
type JSON[T any] struct {
	V     T
	Valid bool
}

func NewJSON[T any](v T) JSON[T] { return JSON[T]{V: v, Valid: true} }

func (j JSON[T]) Value() (driver.Value, error) {
	if !j.Valid {
		return nil, nil
	}
	b, err := json.Marshal(j.V)
	return string(b), err
}

func (j *JSON[T]) Scan(v any) error {
	var b []byte
	switch x := v.(type) {
	case nil:
		j.Valid = false
		return nil
	case []byte:
		b = x
	case string:
		b = []byte(x)
	default:
		return errors.New("unsupported JSON scan type")
	}
	j.Valid = true
	return json.Unmarshal(b, &j.V)
}

func (j JSON[T]) MarshalJSON() ([]byte, error) {
	if !j.Valid {
		return []byte("null"), nil
	}
	return json.Marshal(j.V)
}

func (j *JSON[T]) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		j.Valid = false
		return nil
	}
	j.Valid = true
	return json.Unmarshal(b, &j.V)
}

// GormDataType lets GORM treat the generic wrapper as a JSON column.
func (JSON[T]) GormDataType() string { return "json" }

func Ptr[T any](v T) *T { return &v }

func Deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// Set is a MySQL SET column: stored as a comma-separated string, NULL/empty when no members.
type Set []string

// GormDataType lets GORM treat the slice as a scalar column.
func (Set) GormDataType() string { return "string" }

func (s Set) Value() (driver.Value, error) {
	if len(s) == 0 {
		return nil, nil
	}
	return strings.Join(s, ","), nil
}

func (s *Set) Scan(v any) error {
	var raw string
	switch x := v.(type) {
	case nil:
		*s = nil
		return nil
	case []byte:
		raw = string(x)
	case string:
		raw = x
	default:
		return errors.New("unsupported SET scan type")
	}
	*s = nil
	if raw != "" {
		*s = strings.Split(raw, ",")
	}
	return nil
}
