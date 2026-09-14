-- Rename the managed cloud computer display name after de-branding.
-- +goose Up
UPDATE computers SET name = '全能个人企业云' WHERE name = 'Cumora Cloud';

-- +goose Down
UPDATE computers SET name = 'Cumora Cloud' WHERE name = '全能个人企业云';
