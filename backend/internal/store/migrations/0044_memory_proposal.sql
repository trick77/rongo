-- The rule a turn offered to keep, while the reader has not decided: rongo
-- never keeps one on its own, a word list judging "this lasts" saved
-- corrections as rules and missed real ones. JSON of memory.Proposal, empty
-- on every other turn and again once the reader said Remember or No, so a
-- reload draws the card only while it is still a question.
ALTER TABLE messages ADD COLUMN memory_proposal TEXT NOT NULL DEFAULT '';
