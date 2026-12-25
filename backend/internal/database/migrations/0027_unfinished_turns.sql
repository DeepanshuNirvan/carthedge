-- A chat turn is marked while it runs. One still marked long after was cut off
-- by a restart: its buyer is waiting for an answer nobody is writing.
alter table conversations add column turn_at timestamptz;
create index idx_conversations_turn on conversations(turn_at) where turn_at is not null;
