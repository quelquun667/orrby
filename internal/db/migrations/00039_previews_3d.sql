-- Previews of 3D models (STL, OBJ, 3MF, glTF): the worker draws their
-- thumbnails (internal/model3d). The triggers of 00010 name the image types
-- they queue; two more triggers queue the 3D types, and the 3D files
-- already there are queued once, to be read again: their type and their
-- thumbnail state are written by the worker (SetNodePreview), after it
-- read them. Only additions: no row of nodes is written here.

-- +goose Up

-- A new 3D file of a managed space is queued, as nodes_preview_insert
-- queues an image. A file of a mounted space is queued by
-- nodes_preview_insert already (its rel_path).
-- +goose StatementBegin
CREATE TRIGGER nodes_preview_insert_3d AFTER INSERT ON nodes
WHEN NEW.is_dir = 0 AND NEW.deleted_at IS NULL AND NEW.rel_path IS NULL
    AND NEW.mime IN ('model/stl', 'model/obj', 'model/3mf', 'model/gltf+json', 'model/gltf-binary')
BEGIN
    DELETE FROM preview_jobs WHERE node_id = NEW.id;
    INSERT INTO preview_jobs (node_id) VALUES (NEW.id);
    UPDATE nodes SET thumb_state = 'pending' WHERE id = NEW.id;
END;
-- +goose StatementEnd

-- A 3D file whose content changed is queued again, with a new job id, and
-- its thumbnail is pending, as nodes_preview_change does for an image.
-- +goose StatementBegin
CREATE TRIGGER nodes_preview_change_3d AFTER UPDATE OF size, object_key, fs_mtime_ns, fs_ctime_ns ON nodes
WHEN NEW.is_dir = 0
    AND (OLD.size IS NOT NEW.size OR OLD.object_key IS NOT NEW.object_key
         OR OLD.fs_mtime_ns IS NOT NEW.fs_mtime_ns OR OLD.fs_ctime_ns IS NOT NEW.fs_ctime_ns)
    AND NEW.mime IN ('model/stl', 'model/obj', 'model/3mf', 'model/gltf+json', 'model/gltf-binary')
BEGIN
    DELETE FROM preview_jobs WHERE node_id = NEW.id;
    INSERT INTO preview_jobs (node_id) VALUES (NEW.id);
    UPDATE nodes SET thumb_state = 'pending' WHERE id = NEW.id;
END;
-- +goose StatementEnd

-- The 3D files already there, by their name: stored before this version,
-- their type is text/plain, application/octet-stream or another. The
-- worker reads each one (typeIsSure says no for a 3D name).
INSERT INTO preview_jobs (node_id)
SELECT id FROM nodes
WHERE is_dir = 0 AND deleted_at IS NULL
    AND (lower(name) LIKE '%.stl' OR lower(name) LIKE '%.obj' OR lower(name) LIKE '%.3mf'
         OR lower(name) LIKE '%.gltf' OR lower(name) LIKE '%.glb')
    AND NOT EXISTS (SELECT 1 FROM preview_jobs j WHERE j.node_id = nodes.id)
ORDER BY created_at, id;

-- +goose Down
DROP TRIGGER nodes_preview_change_3d;
DROP TRIGGER nodes_preview_insert_3d;
