-- When the callback of a finished scan is to be sent. It is set in the
-- same update that stores the outcome and cleared once the delivery has
-- ended, so a callback survives the worker that was sending it. NULL means
-- that there is nothing to send.
ALTER TABLE scans ADD COLUMN callback_due_at timestamptz;

-- Workers look for due callbacks every few seconds. Almost no row has one.
CREATE INDEX scans_callback_due_idx ON scans (callback_due_at)
    WHERE callback_due_at IS NOT NULL;
