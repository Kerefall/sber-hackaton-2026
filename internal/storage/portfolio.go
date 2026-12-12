package storage

import (
	"context"

	"github.com/pulse/career-assistant/internal/domain"
)

const portfolioCols = `id, kind, title, description, url, skills, source, ref_kind, ref_id, occurred_at, hidden, created_at, updated_at, user_id`

func scanPortfolio(row interface{ Scan(...any) error }) (*domain.PortfolioItem, error) {
	var p domain.PortfolioItem
	if err := row.Scan(&p.ID, &p.Kind, &p.Title, &p.Description, &p.URL, &p.Skills, &p.Source, &p.RefKind, &p.RefID,
		&p.OccurredAt, &p.Hidden, &p.CreatedAt, &p.UpdatedAt, &p.UserID); err != nil {
		return nil, mapErr(err)
	}
	return &p, nil
}

// AddPortfolioItem сохраняет запись. Для автоматических записей (ref_id задан) повтор
// ничего не меняет и возвращает false.
func (s *Store) AddPortfolioItem(ctx context.Context, p *domain.PortfolioItem) (bool, error) {
	row := s.pool.QueryRow(ctx, `INSERT INTO portfolio_items(user_id, kind, title, description, url, skills, source, ref_kind, ref_id, occurred_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (user_id, ref_kind, ref_id) WHERE ref_id <> '' DO NOTHING RETURNING `+portfolioCols,
		p.UserID, p.Kind, p.Title, p.Description, p.URL, nz(p.Skills), p.Source, p.RefKind, p.RefID, p.OccurredAt)
	got, err := scanPortfolio(row)
	if err == domain.ErrNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	*p = *got
	return true, nil
}

func (s *Store) GetPortfolioItem(ctx context.Context, id string) (*domain.PortfolioItem, error) {
	return scanPortfolio(s.pool.QueryRow(ctx, `SELECT `+portfolioCols+` FROM portfolio_items WHERE id=$1`, id))
}

func (s *Store) UpdatePortfolioItem(ctx context.Context, p *domain.PortfolioItem) error {
	tag, err := s.pool.Exec(ctx, `UPDATE portfolio_items SET kind=$2, title=$3, description=$4, url=$5, skills=$6, occurred_at=$7,
		hidden=$8, updated_at=now() WHERE id=$1`, p.ID, p.Kind, p.Title, p.Description, p.URL, nz(p.Skills), p.OccurredAt, p.Hidden)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) DeletePortfolioItem(ctx context.Context, id string) error {
	return s.deleteBy(ctx, "portfolio_items", id)
}

func (s *Store) ListPortfolio(ctx context.Context, userID string) ([]domain.PortfolioItem, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+portfolioCols+` FROM portfolio_items WHERE user_id=$1 ORDER BY occurred_at DESC, created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.PortfolioItem{}
	for rows.Next() {
		p, err := scanPortfolio(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}
