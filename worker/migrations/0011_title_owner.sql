-- Who set each chat's title (worker/src/title-owner.ts): `unset` while it is only the first message's summary, `agent`
-- once an agent named the chat, `user` once the sender renamed it. A title, once set, changes only by the table there.
ALTER TABLE chats ADD COLUMN title_set_by TEXT NOT NULL DEFAULT 'unset'
  CHECK (title_set_by IN ('unset', 'agent', 'user'));

-- Every chat that is already here has its name: none is renamed by the agent's next title.
UPDATE chats SET title_set_by = 'agent';
