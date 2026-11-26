-- F3: conteudo do disco quando a edicao comecou (gzip), para o diff de tres vias do conflito
-- (base, disco, rascunho; spec 13.3). NULL = arquivo novo.
-- +goose Up
ALTER TABLE content_draft_files ADD COLUMN base_content BLOB;

-- +goose Down
ALTER TABLE content_draft_files DROP COLUMN base_content;