-- F3: tamanho do mundo e imagem de cada mapa para a tela Spawns no mapa (spec 13.2). A imagem e
-- enviada pelo operador e fica em <ORD_DATA_DIR>/maps/; o ToxicLoopZ nao distribui mapas de terceiros.
-- +goose Up
CREATE TABLE map_settings (
    map         TEXT PRIMARY KEY,
    world_size  REAL,
    image_ext   TEXT,
    updated_by  TEXT NOT NULL,
    updated_at  INTEGER NOT NULL
);

-- +goose Down
DROP TABLE map_settings;