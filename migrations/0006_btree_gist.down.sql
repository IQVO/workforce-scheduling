-- Removes the extension of the up migration. It fails, and so leaves it in place, while an object still depends on
-- it (the schema of 0007 goes first, in the order of the downs).
DROP EXTENSION IF EXISTS btree_gist;
