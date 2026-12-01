-- A routine's version: a number that grows with every change, so a confirmation names the exact
-- version the person read and two changes can never share one, whatever the clock says.

ALTER TABLE routines ADD COLUMN version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1);
