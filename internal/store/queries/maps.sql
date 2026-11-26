-- name: GetMapSettings :one
SELECT * FROM map_settings WHERE map = ?;

-- name: UpsertMapWorldSize :exec
INSERT INTO map_settings (map, world_size, updated_by, updated_at) VALUES (?, ?, ?, ?)
ON CONFLICT (map) DO UPDATE SET world_size = excluded.world_size, updated_by = excluded.updated_by, updated_at = excluded.updated_at;

-- name: UpsertMapImage :exec
INSERT INTO map_settings (map, image_ext, updated_by, updated_at) VALUES (?, ?, ?, ?)
ON CONFLICT (map) DO UPDATE SET image_ext = excluded.image_ext, updated_by = excluded.updated_by, updated_at = excluded.updated_at;