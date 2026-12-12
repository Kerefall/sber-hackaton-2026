-- Маркировка неопределённости в карте траектории: чего нет в каталоге и каких данных не хватает.
ALTER TABLE trajectories ADD COLUMN IF NOT EXISTS uncertainty JSONB NOT NULL DEFAULT '[]';

-- Шаг-тест ссылается не на строку каталога, а на тест платформы: "ability:logic", "skillcheck:sql".
-- Поэтому ref_id становится текстом; соединения с каталогом сравнивают id::text.
ALTER TABLE trajectory_steps ALTER COLUMN ref_id TYPE TEXT USING ref_id::text;
