package domain

import "time"

type SKU struct {
	ID        string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}
