# Recovering on a new machine

The server is gone, or can't be trusted to come back. This page takes one person from there to
people working again on a new machine, from the backup repository. Follow it in order.

It is written for the [step-by-step install](../deploy/INSTALL.md) with
[backups in an append-only repository](install.md#backups-the-server-cant-delete). To put an older
backup back on a machine that still works, use [Restore](install.md#restore) instead.

**The one rule: the old server is stopped, and you have proof, before the new one starts.** Two
running servers don't share anything: each takes writes the other never sees, and nobody can merge
them afterwards. Moving the address last doesn't prevent that. A restored server runs routines,
sends reminders and emails and asks payment providers for news from the moment it starts, whether or
not anyone can reach it.

## Before you need it

Have these somewhere other than the server:

- the backup repository's address and password, and its client certificate if it has one
  (`TASKTO_BACKUP_DIR` in the install's inputs);
- the install's inputs, `~/.config/taskto-install.env`, which hold no secret;
- a way into the backup host, the DNS records and the provider's console, that doesn't go through
  the server;
- a way to reach your people that isn't taskto.ai.

## Who does what

One person decides and follows the steps. Write down the time (UTC) at the start of each one: it
tells people how long it takes, and shows you what to improve.

| Step | Can run at the same time as |
|---|---|
| 1. Decide | |
| 2. Stop the old server, with proof | 3 |
| 3. Prepare the new machine | 2 |
| 4. Fetch the backup | |
| 5. Restore | |
| 6. Start, and check in private | |
| 7. Move the address | |
| 8. Finish | |

## 1. Decide

Recover when the machine is lost, or when getting it back will take longer than you can wait. If it
is only the software that is down (the machine answers, its disk is whole), look at
[an update that failed](install.md#when-an-update-fails) and the server's log first: nothing is lost
that way.

**What a recovery loses.** Know this before you start:

- Everything written since the newest backup began: documents, cards, messages, app records,
  settings, invitations. When that was: `docker compose run --rm backup snapshots` (step 4), or the
  last answer your monitoring kept of `/healthz/backup`.
- If you can still log in to the old machine, step 2 takes one last backup, and then nothing is lost.
- Everyone's sign-in, access tokens, SCIM tokens and Google directory connections. People sign in
  again, and admins connect them again.
- The CLI workers' home directories: people sign in to their CLIs again.

**What comes back that shouldn't.** The backup carries a copy of the
[removals log](install.md#the-removals-log), so everyone removed, disabled or deleted before the
newest backup stays out, even if you restore an older one. Three things still come back:

- people removed after the newest backup. No copy knows about them;
- a role that was lowered, a conversation's share or an app's role that was ended after the backup
  you restore. The log holds the loss of membership and of the account only;
- [legal holds](install.md#legal-holds-and-retention-windows) released after it. Holds placed after
  it are missing.

Write down now what you remember of those, for step 6.

**Tell people**, on a channel that isn't taskto.ai: it is down, you are recovering it, and what they
wrote since the time of the newest backup may be lost, so they should keep their own copies.

## 2. Stop the old server, with proof

Take the first of these that you can do. Don't go on to step 5 without one of the three.

### You can log in to the old machine

On the old machine, as root. The updater goes first, so it can't start the server again:

```sh
cd /srv/taskto
touch /etc/taskto/update.hold
for u in taskto-update.timer taskto-update-check.timer taskto-update-request.path taskto-restore-drill.timer; do
  systemctl disable --now "$u" 2>/dev/null || true
done
docker compose stop
```

If its disk still works, take the last backup now, with the server stopped. It holds everything:

```sh
docker compose run --rm -T backup-schedule -now
docker compose run --rm backup snapshots     # the newest is from a moment ago
```

Then remove the containers, so a reboot starts nothing. Never add `-v`: it deletes the data.

```sh
docker compose down
```

**Proof**: this prints `STOPPED`.

```sh
[ -z "$(docker ps -q --filter label=com.docker.compose.project=taskto)" ] && echo STOPPED
```

### You can't log in, but you control the machine

Power it off in the provider's console, or by hand. Turn off anything that starts it again: an
automatic restart, a high-availability group, a scheduled start. Don't delete it: its disk may hold
what the newest backup doesn't.

**Proof**: the console says it is off, and stays off when you look again a few minutes later. A
machine that doesn't answer is not proof: it may only have lost its network, and be working.

### You can't log in, and can't power it off

Cut it off from the network, both ways, from outside the machine: the provider's firewall with no
rule that allows anything, its port on the switch, or its virtual network interface detached. Ask
the provider to do it if you can't.

**Proof**: whoever controls the network confirms that nothing goes in or out. An address that
stopped answering is not proof.

If nobody can do that either, **stop here**. Moving the DNS doesn't stop the old server: people's
devices remember the old address for a while, and its routines run without anyone. Wait until you
have one of the three proofs.

### Always: take away its access to the backups

The old machine may come back, and would then add its backups beside the new server's. On the
[backup host](install.md#1-the-backup-host), give the server's user a new password:

```sh
docker compose exec rest-server create_user taskto   # the same user; asks for the new password
docker compose restart rest-server
```

Put the new password in the address in `$TASKTO_BACKUP_DIR/repository`, on your machine and in your
password manager. The repository's own password, in `password`, stays the same. With a bucket instead
of a backup host, replace the server's key there.

Do this after the last backup above, not before it.

## 3. Prepare the new machine

It can run while you work on step 2, since nothing starts yet.

Use the same `~/.config/taskto-install.env`, with `TASKTO_SSH` changed to the new machine (and
`TASKTO_LAN_IP` in `traefik` mode). `TASKTO_VERSION` is the lost server's version, or a newer one:
an older one can't read its data. The lost server's version is in your monitoring's last answer of
`/healthz`; if you don't know it, use the newest release.

Run steps 0 to 8 of the [install](../deploy/INSTALL.md), and **stop before step 9**: it would start
a new, empty server.

In `caddy` mode the check of step 2 fails with "resolves to …, which isn't on this VM". That is
right: the name still points at the old machine. Go on, and run that check again in step 7. Any
other failure is a real one.

**Check**, on the new machine, as root: nothing of taskto.ai runs, and it has no data yet.

```sh
cd /srv/taskto
[ -z "$(docker compose ps -aq)" ] && ! docker volume inspect taskto_data >/dev/null 2>&1 && echo OK
```

If a server already ran here, remove its empty data first, once you are sure that this is the new
machine: `docker compose down`, then `docker volume rm taskto_data taskto_removals-log`.

## 4. Fetch the backup

Copy the repository's address and password to the new machine, from yours:

```sh
. ~/.config/taskto-install.env
for f in repository password client.pem; do
  [ -e "$TASKTO_BACKUP_DIR/$f" ] || continue
  ssh -o BatchMode=yes "$TASKTO_SSH" \
    "sudo -n sh -c 'umask 077; cat > /srv/taskto/backup/$f && chown 65532:65532 /srv/taskto/backup/$f'" \
    < "$TASKTO_BACKUP_DIR/$f"
done
```

The rest of this step and the next two run on the new machine, as root, in one shell:

```sh
set -o pipefail
umask 077
mkdir -p /root/recovery
cd /srv/taskto
docker compose run --rm backup snapshots
```

Take the ID of the newest snapshot, and look at its time: what was written after it is lost. Use the
ID and not `latest`, so there is no doubt later about what you restored. The disk needs room for the
archive and the data, about twice the data's size.

```sh
NEWEST=0123abcd                              # the newest snapshot's ID
docker compose run --rm -T backup dump "$NEWEST" /taskto.tar > /root/recovery/newest.tar && echo FETCHED
tar --occurrence=1 -xOf /root/recovery/newest.tar taskto-backup.json; echo
grep '^TASKTO_VERSION=' .env
```

The last two lines are the version that made the backup and the version installed here. The
installed one must be the same or newer. If it is older, set `TASKTO_VERSION` to the backup's and
run the install's steps 0, 1, 6, 7 and 8 again.

**Restoring an older snapshot**, because the newest holds the damage you are recovering from: fetch
that one as well, into `/root/recovery/restore.tar`. Keep the newest: its removals log is the one
to use, whichever data you restore.

## 5. Restore

**Do you have the proof of step 2?** This is the last moment to ask before a second server exists.

First the removals log, always from the newest snapshot, then the data:

```sh
RESTORE=/root/recovery/newest.tar            # or /root/recovery/restore.tar, for an older one
docker compose run --rm --no-deps -T taskto restore-removals-log - < /root/recovery/newest.tar
docker compose run --rm --no-deps -T taskto restore -verify -require-sealed - < "$RESTORE" 2>&1 \
  | tee /root/recovery/restore.log && echo RESTORED
```

It must end with `RESTORED`. Each step of `-verify` says `pass`, or `skipped` with its reason
([what each one checks](install.md#restore)).

| What it says | What to do |
|---|---|
| a step says `fail` | Don't start this data. Fetch the snapshot before it and restore that one, with the newest snapshot's removals log. The failed restore's data has to go first: `docker volume rm taskto_data` |
| `the backup carries no removals log` | The backup is from before backups carried one. Add `-without-removals-log` after `restore`, and remove again by hand whoever was removed since it |
| `warning removals_left_no_admin` | A workspace has no admin left. Give one back now, before the start: [`taskto grant-admin`](install.md#the-removals-log) |
| the removals log is a copy, as of a time | Expected. Who was removed after that time is in no copy: step 6 |

## 6. Start, and check in private

Start the server and the CLI worker only. Caddy waits for the address, since it can't get a
certificate before the name points here.

```sh
docker compose up -d --no-build --pull never --wait --wait-timeout 300 taskto cli-worker
curl -sS http://127.0.0.1:8080/healthz; echo
curl -sS http://127.0.0.1:8080/api/setup; echo
curl -sS http://127.0.0.1:8080/healthz/ready; echo
```

`/healthz` says `"status":"ok"` and the right version. `/api/setup` says `"needed":false`; `true`
means that the server is empty and the restore didn't reach it: stop, and go back to step 5.
`/healthz/ready` says `"ready":true` once the start-up work is done, which takes longer with more
data; people can already work before that.

Now look at it as an admin, without opening it to anyone. From your machine:

```sh
. ~/.config/taskto-install.env
ssh -N -L 8080:127.0.0.1:8080 "$TASKTO_SSH"
```

Open `http://localhost:8080` in Chrome or Firefox and sign in with your password. (Safari doesn't
keep a secure cookie without HTTPS. Single sign-on needs the real address, so it has to wait.)

- Open a few documents, a board, an app and a conversation. The newest changes you see are from
  about the time of the snapshot.
- Compare the members and the disabled accounts with your notes from step 1, and remove again
  whoever came back. Do the same for roles.
- Place the missing legal holds again, and release those that came back.
- Cancel again any account deletion that had been cancelled after the backup.

Do this before step 7: once the address moves, whoever came back can sign in.

**You can still turn back.** Until the address moves, `docker compose down` here ends the recovery,
and the old server can start again, if it is whole. What the new one did meanwhile (a routine's run,
an email) stays done.

## 7. Move the address

Look at the proof of step 2 once more: is the old machine still off?

**`caddy` mode.** Point the domain's `A` record at the new machine, and change or remove its `AAAA`
record. With an address that moves between machines (a floating IP), move that instead. Then, on your
machine, wait until the name answers with the new address:

```sh
. ~/.config/taskto-install.env
dig +short "$TASKTO_DOMAIN" A; dig +short "$TASKTO_DOMAIN" AAAA
```

Some people see the old address until the record's time to live has passed. They get no answer, since
the old server is off.

**`traefik` mode.** Point Traefik's service at the new machine's address. The name doesn't change.

Then run the install's checks and steps, in this order: the check of step 2 (`caddy` mode), step 9,
which now starts Caddy and the backup schedule too, step 10 (`traefik` mode), and the checks of
steps 11, 12, 13 and 14. When step 14 prints `OK`, people can work.

## 8. Finish

**Tell people** that it is back, and:

- everyone signs in again, with the password and the two-factor codes they had at the time of the
  backup;
- what they wrote after that time (say it, with the time zone) is gone, so they enter it again;
- people make new access tokens for their agents and scripts, and sign in to their CLIs again;
- a paired computer connects again by itself; one that was paired after the backup is paired again.

**The same day:**

1. Run steps 15 to 17 of the install: backups, updates and the restore drill. Until step 15 prints
   `OK`, the new server has no backup of its own.
2. Admins make new SCIM tokens and connect the Google directory again.
3. Replace the keys the archive held, if anyone else could have read it: the payment providers'
   keys and the model providers' ([why](install.md#backups)).
4. Check that monitoring watches the new machine.
5. Remove the unencrypted archives: `rm -r /root/recovery` on the new machine, once you have kept
   `restore.log`.

**The old machine.** Keep it off. If it held work that no backup has, copy what you need from its
disk, by hand, with taskto.ai not running on it. Delete the machine, with its disk, when nobody needs
anything from it: the disk holds everything in clear, `server.key` included.

**Write down** the time each step took and every place where this page was wrong or unclear, and fix
it.
