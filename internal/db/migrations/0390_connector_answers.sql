ALTER TABLE workspace_keys ADD COLUMN answer_pin BLOB CHECK (answer_pin IS NULL OR endpoint <> '');
CREATE TRIGGER connector_rebound AFTER UPDATE OF name, endpoint, tool, header, source, sealed ON workspace_keys
BEGIN
    UPDATE workspace_keys SET answer_pin = NULL, version = version + 1 WHERE id = NEW.id;
END;
