package db

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type rowQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}
