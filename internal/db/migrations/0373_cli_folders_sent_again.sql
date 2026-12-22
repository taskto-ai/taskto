-- A row could stay ready after a send that removed files from the worker's folder and broke off, and
-- what the folder lacks is deleted from the space at the next save. Nothing says which rows those are,
-- so every working folder is removed and sent again at its conversation's next turn. What an agent
-- changed there and was not saved yet goes with it: in a turn the upgrade interrupted, on a computer
-- that was offline, or in the folder of a disabled account.
UPDATE cli_file_copies SET ready = 0;
