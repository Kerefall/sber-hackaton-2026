-- Перестройка траекторий: дата старта (для оценки темпа) и ссылка на версию, которая заменила эту.
ALTER TABLE trajectories ADD COLUMN started_at TIMESTAMPTZ;
ALTER TABLE trajectories ADD COLUMN replaced_by UUID REFERENCES trajectories(id) ON DELETE SET NULL;
UPDATE trajectories SET started_at = updated_at WHERE status = 'active';
