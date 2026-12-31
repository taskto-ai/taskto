# Recovering on a new machine

The server is gone, or can't be trusted to come back. This page takes one person from there to
people working again on a new machine, from the backup repository. Follow it in order.

It is written for the [step-by-step install](../deploy/INSTALL.md) with
[backups in an append-only repository](install.md#backups-the-server-cant-delete). To put an older
backup back on a machine that still works, use [Restore](install.md#restore) instead. How long each
step took in a practice run is in [sizing.md](sizing.md#measured-on-named-hardware).

**The one rule: the old server is stopped, and you have proof, before the new one starts.** Two
running servers don't share anything: each takes writes the other never sees, and nobody can merge
them afterwards. Moving the address last doesn't prevent that. A restored server sends
reminders and emails and asks payment providers for news from the moment it starts, whether or
not anyone can reach it.

## Before you need it

Have these somewhere other than the server:

- the backup repository's address and password, and its client certificate if it has one
  (`TASKTO_BACKUP_DIR` in the install's inputs);
- the install's inputs, `~/.config/taskto-install.env`, which hold no secret;
- **what you added to the install by hand.** A backup holds the data, not the server's settings on
  the host. Keep a copy of `/srv/taskto/.env` and `compose.override.yaml`, of every file they name
  (the [single sign-on](install.md#single-sign-on) providers file, the
  [email](install.md#email) password file) and of `/etc/taskto/update-notify-url` if you made one.
  Some hold secrets: a password manager, never a repository;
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
  settings, invitations. When that was, on the backup host: `docker compose run --rm prune snapshots`
  in its directory, which needs the repository's password in `prune/password` there
  ([how](install.md#3-removing-old-snapshots-on-the-backup-host-only)). With [hourly backups](install.md#every-hour-instead) it is about an hour, with
  nightly ones up to a day. If you can still log in to the old machine, step 2 takes one last backup, and
  then nothing of this is lost.
- Settings kept on the old machine only, if you have no copy ([above](#before-you-need-it)).
- Everyone's sign-in, access tokens, SCIM tokens and Google directory connections. People sign in
  again, and admins connect them again.
- The CLI workers' home directories: people sign in to their CLIs again.

**What comes back that shouldn't.** The backup carries a copy of the
[removals log](install.md#the-removals-log), so everyone removed, disabled or deleted before the
newest backup stays out, even if you restore an older one. The log holds the loss of membership and
of the account, and nothing else. Whatever else was taken away after the backup you restore is back,
such as:

- people removed after the newest backup. No copy knows about them;
- a role that was lowered, a conversation's share or an app's role that was ended;
- a public link that was withdrawn, an invitation that was revoked, a computer that was unpaired;
- a routine that its owner edited or deleted, in its old form, but paused: the restore
  [pauses every routine](install.md#restore) until its owner turns it on again;
- a password or two-factor setting as it was before the person changed it, and a provider or
  integration key that was replaced or removed;
- a shared space's or a workspace's deletion that had been cancelled;
- [legal holds](install.md#legal-holds-and-retention-windows) that were released. Holds placed after
  the backup are missing, which is worse: step 5 says what to do about it before the start.

Write down now what you know of those, for steps 5 and 6. If you forward the
[audit log](audit.md#forwarding-to-a-siem), its last events list them.

**Tell people**, on a channel that isn't taskto.ai: it is down, you are recovering it, and what they
wrote since the time of the newest backup may be lost, so they should keep their own copies.

## 2. Stop the old server, with proof

Take the first of these that you can do. Don't go on to step 5 without one of the three.

### You can log in to the old machine

On the old machine, as root. The updater goes first, so it can't start the server again. A unit that
isn't installed gives an error you can ignore:

```sh
cd /srv/taskto
touch /etc/taskto/update.hold
for u in taskto-update.timer taskto-update-check.timer taskto-update-request.path taskto-restore-drill.timer; do
  systemctl disable --now "$u"
done
systemctl is-active taskto-update.service taskto-update-request.service
```

An update that is already running goes on, and would start the server after you stopped it. If the
last command says `active` or `activating` for either, wait until it doesn't. Then:

```sh
docker compose stop
```

Copy the settings you added by hand to your machine now, if you have no copy
([which ones](#before-you-need-it)).

If its disk still works, take the last backup, with the server stopped. It holds everything:

```sh
docker compose run --rm -T backup-schedule -now
docker compose run --rm backup snapshots     # the newest is from a moment ago
```

If that fails (the backup host doesn't answer, say), don't go on without it. Write the backup to a
file, copy the file to your machine, and use it in step 4 as `newest.tar`:

```sh
(umask 077; docker compose run --rm --no-deps -T taskto backup -uncompressed - > /root/taskto-last.tar) && echo SAVED
```

Then remove the containers, so a reboot starts nothing. Never add `-v`: it deletes the data.

```sh
docker compose down
```

**Proof**: this prints `STOPPED`. If Docker doesn't answer, it prints an error instead, and that is no
proof: containers can outlive it. Power the machine off (below).

```sh
ids=$(docker ps -q --filter label=com.docker.compose.project=taskto) \
  && [ -z "$ids" ] \
  && ! systemctl is-active -q taskto-update.service taskto-update-request.service \
  && echo STOPPED
```

### You can't log in, but you control the machine

Power it off in the provider's console, or by hand. Turn off anything that starts it again: an
automatic restart, a high-availability group, a scheduled start. Don't delete it: its disk may hold
what the newest backup doesn't.

**Never start it normally again**, not even to look at its disk: its containers start with it, and
the server with them. To read the disk, use the provider's rescue system, or attach it to another
machine. If the disk is whole and what it holds since the newest backup matters, do that before step
5, since nobody can merge it into the new server afterwards.

**Proof**: the console says it is off, and stays off when you look again a few minutes later. A
machine that doesn't answer is not proof: it may only have lost its network, and be working.

### You can't log in, and can't power it off

Cut it off from the network, both ways, from outside the machine: the provider's firewall with no
rule that allows anything, its port on the switch, or its virtual network interface detached. Ask
the provider to do it if you can't.

**Proof**: whoever controls the network confirms that nothing goes in or out. An address that
stopped answering is not proof.

The server is still running in there. Keep the network cut until the machine is powered off, and
tell everyone who could restore it.

If nobody can do that either, **stop here**. Moving the DNS doesn't stop the old server: people's
devices remember the old address for a while, and its routines run without anyone. Wait until you
have one of the three proofs.

### Always: take away its access to the backups

The old machine may come back, and would then add its backups beside the new server's. Do this after
the last backup above, not before it. On the [backup host](install.md#1-the-backup-host), give the
server's user a new password:

```sh
docker compose exec rest-server create_user taskto   # the same user; asks for the new password
docker compose restart rest-server
```

To set it with no prompt, from a file that holds only the password:

```sh
docker compose exec -T rest-server htpasswd -iB /data/.htpasswd taskto < password-file
docker compose restart rest-server
```

Put the new password in the address in `$TASKTO_BACKUP_DIR/repository`, on your machine and in your
password manager. The repository's own password, in `password`, stays the same. With a bucket instead
of a backup host, replace the server's key there.

The backup host lets only the server in. Let the new machine in, by its address in the firewall or on
the private network, and take the old one out.

## 3. Prepare the new machine

It can run while you work on step 2, since nothing starts yet.

Use the same `~/.config/taskto-install.env`, with `TASKTO_SSH` changed to the new machine (and
`TASKTO_LAN_IP` in `traefik` mode). `TASKTO_VERSION` is the lost server's version, or a newer one:
an older one can't read its data. It must also be newer than `v1.1.0`, which doesn't know the
commands below. The lost server's version is in your monitoring's last answer of `/healthz`; if you
don't know it, use the newest release.

In `traefik` mode, turn Traefik's route for the domain off until step 7.

Run the **check** of step 0 of the [install](../deploy/INSTALL.md) (its Run would write the example
values over your inputs), then steps 1 to 8, and **stop before step 9**: it would start a new, empty
server.

Between steps 6 and 7, put back what you had added by hand: the lines of the old `.env` and
`compose.override.yaml` that step 6 didn't write, and the files they name, with the owner and mode
their section of [install.md](install.md) gives. Single sign-on, email and paired computers are off
until you do. Step 6 writes both files afresh, so do this again whenever you repeat it.

In `caddy` mode the check of step 2 fails with "resolves to …, which isn't on this VM". That is
right: the name still points at the old machine. Go on, and run that check again in step 7, since it
stops at the first failure and hasn't looked at the ports yet. Any other failure is a real one.

**Check**, on the new machine, as root: nothing of taskto.ai runs, and it has no data yet. Run it
before step 4, whose first command creates the empty volumes.

```sh
cd /srv/taskto
ids=$(docker compose ps -aq) && vols=$(docker volume ls -q) && [ -z "$ids" ] \
  && ! grep -qx taskto_data <<<"$vols" && echo OK
```

If a server already ran here, remove its empty data first, once you are sure that this is the new
machine: `docker compose down`, then
`docker volume rm taskto_data taskto_removals-log taskto_cli-homes`. (The last holds the empty
server's installation, and the CLI worker would refuse the restored one.) Its schedule may have sent
backups too: in step 4, don't take one of those for the lost server's.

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
docker compose run --rm -T backup snapshots </dev/null
```

Take the ID of the lost server's newest snapshot, and look at its time: what was written after it is
lost. Use the ID and not `latest`, so there is no doubt later about what you restored. The disk needs
room for the archive and the data, about twice the data's size, and once more for a second archive.

```sh
NEWEST=0123abcd                              # the newest snapshot's ID
docker compose run --rm -T backup dump "$NEWEST" /taskto.tar </dev/null > /root/recovery/newest.tar && echo FETCHED
tar --occurrence=1 -xOf /root/recovery/newest.tar taskto-backup.json; echo
docker compose config --images taskto
```

The last two lines are the version that made the backup and, after the image's name, the version
installed here. The
installed one must be the same or newer. When they are commits, this says so, in a checkout on your
machine: `git merge-base --is-ancestor <backup's> <installed> && echo OK`. If the installed one is
older, set `TASKTO_VERSION` to the backup's, and run the install's steps 1, 6, 7 and 8 again.

**Restoring an older snapshot**, because the newest holds the damage you are recovering from: fetch
that one as well, into `/root/recovery/restore.tar`. Keep the newest: its removals log is the one
to use, whichever data you restore.

## 5. Restore

**Do you have the proof of step 2?** This is the last moment to ask before a second server exists.

First the removals log, always from the newest snapshot, then the data:

```sh
set -o pipefail
cd /srv/taskto
RESTORE=/root/recovery/newest.tar            # or /root/recovery/restore.tar, for an older one
docker compose run --rm --no-deps -T taskto restore-removals-log - < /root/recovery/newest.tar
docker compose run --rm --no-deps -T taskto restore -verify -require-sealed - < "$RESTORE" 2>&1 \
  | tee /root/recovery/restore.log && echo RESTORED
```

It must end with `RESTORED`. Each step of `-verify` says `pass`, or `skipped` when
there was nothing to check: for `sealed_values`, the backup holds no such secrets
([what each one checks](install.md#restore)).

| What it says | What to do |
|---|---|
| a step says `fail` | Don't start this data. Fetch the snapshot before it and restore that one, with the newest snapshot's removals log. The failed restore's data has to go first: `docker volume rm taskto_data` |
| `sealed_values` says `unreadable` | The data is whole, but its `server.key` doesn't open the keys it holds. An older snapshot won't help. Run `docker volume rm taskto_data`, restore the same snapshot again without `-require-sealed`, and enter the provider, integration and single sign-on secrets again after the start |
| `the backup carries no removals log` | It is from before backups carried one, or the log couldn't be read that time. Fetch earlier snapshots until one has it, and use that one for the first command only. If none has, add `-without-removals-log` after `restore`, and remove again by hand whoever was removed since the backup |
| `warning removals_left_no_admin` | A workspace has no admin left. Give one back now, before the start: [`taskto grant-admin`](install.md#the-removals-log) |
| `removals are known only up to` a time | Expected. Who was removed after that time is in no copy: compare the members with your notes from that time on, in step 6 |
| `restore-removals-log` warns with `removals_log_behind` or `removals_log_too_short` | The backup's copy misses removals. Go on, and in step 6 compare the members from the time it names, or, if it names none, from the time of the backup you restore |
| `removals_log_other_installation` | A server already ran on this machine. Remove its empty data and log as the end of step 3 says, once you are sure this is the new machine, and run both commands again |
| `removals_log_diverged` | This machine held a restored copy of your server that has gone on by itself. Stop, and follow [When the two logs differ](install.md#when-the-two-logs-differ): restore a backup the lost server made |

**If a legal hold is missing**, or you aren't sure, stop the clean-ups before the first start. They
run as soon as the server does, and what they remove is gone for good. Under `taskto`'s `environment`
in `compose.override.yaml`:

```yaml
      TASKTO_AUDIT_RETENTION: "off"
      TASKTO_APP_DELETED_RETENTION: "off"
```

Take the two lines out again once the holds are back, and run `docker compose up -d taskto`.

## 6. Start, and check in private

In `traefik` mode, first run step 10 of the install, so that only Traefik reaches the port, and make
sure its route is still off.

Start the server and the CLI worker only. Caddy waits for the address, since it can't get a
certificate before the name points here.

```sh
docker compose up -d --no-build --pull never --wait --wait-timeout 300 taskto cli-worker
curl -sS http://127.0.0.1:8080/healthz; echo
curl -sS http://127.0.0.1:8080/api/setup; echo
curl -sS http://127.0.0.1:8080/healthz/ready; echo
```

`/healthz` says `"status":"ok"` and the right version. `/api/setup` says `"needed":false`; `true`
means that the server is empty and the restore didn't reach it: run `docker compose down` and
`docker volume rm taskto_data`, and go back to step 5.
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
  whoever came back. Do the same for the rest of that list: roles, public links, invitations,
  computers, keys. For a password that was changed because it had leaked, make a reset link.
- Place the missing legal holds again, and release those that came back.
- Look at the pending deletions of accounts, shared spaces and workspaces, and cancel again those that
  had been cancelled. A space's or workspace's goes ahead after the first backup, which step 7
  starts, and can't be undone.

Do all of this before step 7: once the address moves, whoever came back can sign in.

**You can still turn back**, until the address moves, if the old server is whole. In this order:

1. `docker compose down` on the new machine, and the proof of step 2 there: it prints `STOPPED`.
2. On the old machine, put the new password's address in `/srv/taskto/backup/repository` and let the
   machine into the backup host again.
3. There, `docker compose up -d`, then `rm /etc/taskto/update.hold` and `systemctl enable --now` for
   the units step 2 disabled.

What the new server did meanwhile (a reminder, an email) stays done.

## 7. Move the address

Look at the proof of step 2 once more: is the old machine still off?

**`caddy` mode.** Point the domain's `A` record at the new machine, and change or remove its `AAAA`
record. With an address that moves between machines (a floating IP), move that instead, and set it on
the new machine's interface too, or the check of the install's step 2 says it isn't there. Then, on
your machine, wait until the name answers with the new address:

```sh
. ~/.config/taskto-install.env
dig +short "$TASKTO_DOMAIN" A; dig +short "$TASKTO_DOMAIN" AAAA
```

Some people see the old address until the record's time to live has passed. They get no answer, since
the old server is off.

**`traefik` mode.** Point Traefik's service at the new machine's address, and turn the route on. The
name doesn't change.

Then run, in this order: the check of the install's step 2 (`caddy` mode), step 9, and the checks of
steps 11, 12, 13 and 14. Step 9 now starts Caddy and the backup schedule too, and the first backup
begins at once. When step 14 prints `OK`, people can work.

## 8. Finish

**Tell people** that it is back, and:

- everyone signs in again, with the password and the two-factor codes they had at the time of the
  backup;
- what they wrote after that time (say it, with the time zone) is gone, so they enter it again;
- their routines are paused: each person checks theirs and turns on the ones they still want;
- people make new access tokens for their agents and scripts, and sign in to their CLIs again;
- a paired computer should connect again by itself, once paired computers are turned on again (step
  3). One that was paired after the backup is paired again.

**The same day:**

1. Wait until the backup that step 7 started has finished (`/healthz/backup` says `"status":"ok"`),
   and run step 15 of the install. Until it prints `OK`, don't count on the new server's backups.
2. Remove the unencrypted archives, which also makes room for the drill: keep `restore.log`, then
   `rm -r /root/recovery` on the new machine, and any copy on yours.
3. Run steps 16 and 17: updates and the restore drill. The drill fetches the whole backup again, so it
   takes at least as long as step 4 did. People can work meanwhile.
4. Admins make new SCIM tokens and connect the Google directory again.
5. Replace the keys the archive held, if anyone else could have read it: the payment providers'
   keys and the model providers' ([why](install.md#backups)).
6. Check that monitoring watches the new machine.

**The old machine.** Keep it off. If its disk held work that no backup has, copy what you need from
it by hand, through a rescue system or another machine, never by starting it. Delete the machine, with
its disk, when nobody needs anything from it: the disk holds everything in clear, `server.key`
included.

**Write down** the time each step took and every place where this page was wrong or unclear, and fix
it.
