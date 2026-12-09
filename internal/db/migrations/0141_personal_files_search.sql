-- Attachments and personal uploads keep their document storage and versions.
-- Remove only their wiki index entries, including the derived text and vectors.
DELETE FROM search_docs
WHERE space_id IN (SELECT id FROM spaces WHERE kind = 'private')
  AND (path = 'attachments/.personal'
       OR path GLOB 'attachments/.personal/*'
       OR path GLOB 'attachments/[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
       OR path GLOB 'attachments/[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]/*');
