-- A scan can name a URL that is notified once it succeeds or fails, so
-- clients do not have to poll. The URL is validated by the API and every
-- delivery is re-checked against private address ranges by the worker.
ALTER TABLE scans ADD COLUMN callback_url text;
