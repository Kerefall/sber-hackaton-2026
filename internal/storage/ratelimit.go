package storage

import (
	"context"
	"time"
)

// RateHit регистрирует попытку в окне window и сообщает, укладывается ли она в limit.
// Один оператор: INSERT … ON CONFLICT блокирует строку ключа, поэтому одновременные
// запросы с разных экземпляров сервиса считаются строго по очереди. Отклонённая попытка
// в окно не записывается (как и в памяти процесса): заблокированный клиент не продлевает себе блокировку.
func (s *Store) RateHit(ctx context.Context, bucket, keyHash string, limit int, window time.Duration) (bool, error) {
	var allowed bool
	err := s.pool.QueryRow(ctx, `
		INSERT INTO rate_limits AS r (bucket, key_hash, hits, allowed, updated_at)
		VALUES ($1, $2, ARRAY[clock_timestamp()], true, now())
		ON CONFLICT (bucket, key_hash) DO UPDATE SET
			allowed = (SELECT count(*) FROM unnest(r.hits) h WHERE h > clock_timestamp() - make_interval(secs => $3)) < $4,
			hits = CASE
				WHEN (SELECT count(*) FROM unnest(r.hits) h WHERE h > clock_timestamp() - make_interval(secs => $3)) < $4
				THEN ARRAY(SELECT h FROM unnest(r.hits) h WHERE h > clock_timestamp() - make_interval(secs => $3) ORDER BY h) || clock_timestamp()
				ELSE ARRAY(SELECT h FROM unnest(r.hits) h WHERE h > clock_timestamp() - make_interval(secs => $3) ORDER BY h)
			END,
			updated_at = now()
		RETURNING allowed`, bucket, keyHash, window.Seconds(), limit).Scan(&allowed)
	if err != nil {
		return true, mapErr(err)
	}
	return allowed, nil
}

// PurgeRateLimits удаляет ключи, по которым не было запросов дольше olderThan.
func (s *Store) PurgeRateLimits(ctx context.Context, olderThan time.Duration) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM rate_limits WHERE updated_at < now() - make_interval(secs => $1)`, olderThan.Seconds())
	if err != nil {
		return 0, mapErr(err)
	}
	return tag.RowsAffected(), nil
}
