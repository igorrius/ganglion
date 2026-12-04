-- The files people sent to the node (R-FILE-1, ADR-0119). One row per file of
-- a message, written when the message becomes a turn; the bytes are fetched
-- later and kept outside the database under their digest. Times are Unix ms
-- UTC. The name and mime are the sender's words: outside text.
CREATE TABLE files (
    id          TEXT    PRIMARY KEY,     -- the node's own id, "f" and seven characters
    conv        TEXT    NOT NULL,        -- the conversation the file came in
    msg_ref     TEXT    NOT NULL,        -- the channel's reference of the message
    sender      TEXT    NOT NULL,        -- the principal who sent it
    channel     TEXT    NOT NULL,        -- the transport that holds the bytes
    channel_ref TEXT    NOT NULL,        -- the channel's own reference (Telegram's file_id)
    kind        TEXT    NOT NULL,        -- document, photo, voice, ...
    name        TEXT    NOT NULL,
    mime        TEXT    NOT NULL,
    size        INTEGER NOT NULL,        -- bytes the channel reported; 0 when it did not
    digest      TEXT    NOT NULL DEFAULT '', -- SHA-256 in hex; empty until fetched
    fetched_ms  INTEGER NOT NULL DEFAULT 0,
    created_ms  INTEGER NOT NULL,
    UNIQUE (channel, channel_ref, conv, msg_ref)
);
CREATE INDEX files_conv ON files (conv);
CREATE INDEX files_digest ON files (digest);
CREATE INDEX files_created ON files (created_ms);
