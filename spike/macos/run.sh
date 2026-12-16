#!/bin/bash
cd "$(dirname "$0")"
HERE=$PWD
W=$(cd $(mktemp -d /tmp/spike.XXXXXX) && pwd -P)
UIDN=$(id -u)
USERN=$(id -un)
hdr() { echo; echo "===== $* ====="; }
tmo() { perl -e 'alarm shift; exec @ARGV' "$@"; }

hdr "ENV"
sw_vers
uname -m
echo "runner image: ${ImageOS:-?} ${ImageVersion:-?}"
echo "user=$USERN uid=$UIDN"
sudo -n true && echo "RESULT passwordless sudo: yes"
csrutil status 2>&1
echo "gatekeeper: $(spctl --status 2>&1)"

hdr "BUILD"
go build -o $W/peer ./peer || echo "FAIL build peer"
go build -o $W/protect ./protect || echo "FAIL build protect"
go build -o $W/hello ./hello || echo "FAIL build hello"
clang -o $W/attach attach.c && echo "built attach"
clang -o $W/fdexec fdexec.c && echo "built fdexec"
chmod -R a+rx $W

hdr "1a GUI SESSION OF RUNNER USER"
echo "console owner: $(stat -f %Su /dev/console)"
echo "managername: $(launchctl managername)"
launchctl print gui/$UIDN 2>&1 | head -20
echo "--- gui domain print exit=$?"
launchctl print user/$UIDN 2>&1 | head -5
who
pgrep -lx WindowServer || echo "no WindowServer process"
pgrep -lx loginwindow || echo "no loginwindow process"
echo "security list-keychains: $(security list-keychains 2>&1 | tr '\n' ' ')"
echo "security default-keychain: $(security default-keychain 2>&1)"

hdr "1b ROOT BOOTSTRAP INTO gui/UID"
LABEL=ai.taskto.spike.session
PLIST=/Library/LaunchAgents/$LABEL.plist
sudo tee $PLIST >/dev/null <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>$LABEL</string>
<key>ProgramArguments</key><array><string>/bin/sh</string><string>-c</string><string>id > $W/job.id; launchctl managername > $W/job.manager; security default-keychain > $W/job.keychain 2>&1; echo \$\$ > $W/job.pid; exec $W/hello</string></array>
<key>RunAtLoad</key><false/>
<key>LimitLoadToSessionType</key><string>Aqua</string>
</dict></plist>
PL
sudo chown root:wheel $PLIST; sudo chmod 644 $PLIST
sudo launchctl bootstrap gui/$UIDN $PLIST; echo "bootstrap exit=$?"
sudo launchctl kickstart gui/$UIDN/$LABEL; echo "kickstart exit=$?"
sleep 3
sudo launchctl print gui/$UIDN/$LABEL 2>&1 | grep -E "state|pid|program|domain|session|uid" 
PIDL=$(sudo launchctl print gui/$UIDN/$LABEL 2>&1 | awk '/^[ \t]*pid = /{print $3; exit}')
echo "RESULT pid from launchctl print: '$PIDL'; pid written by job: '$(cat $W/job.pid 2>/dev/null)'"
echo "job id: $(cat $W/job.id 2>/dev/null)"
echo "job managername: $(cat $W/job.manager 2>/dev/null)"
echo "job default keychain: $(cat $W/job.keychain 2>/dev/null)"
if [ -n "$PIDL" ]; then ps -o pid,ppid,uid,user,comm -p $PIDL; fi
echo "--- is job's launchd pid = hello pid?"; pgrep -x hello
sudo launchctl bootout gui/$UIDN/$LABEL; echo "bootout exit=$?"
sudo rm -f $PLIST

hdr "1c launchctl asuser"
sudo launchctl asuser $UIDN /usr/bin/id; echo "asuser exit=$?"
sudo launchctl asuser $UIDN /bin/sh -c 'echo asuser pid=$$ managername=$(launchctl managername)'
sudo launchctl asuser $UIDN $W/hello & 
sleep 2; ASP=$!; echo "asuser child pid (sudo) $ASP"; pgrep -x hello -l; ps -o pid,ppid,uid,comm -p $(pgrep -x hello | head -1)
pkill -x hello; sudo pkill -x hello; wait 2>/dev/null

hdr "1d PEERCRED / PEERPID"
echo "--- socketpair as user"; $W/peer pair
echo "--- socketpair as root"; sudo $W/peer pair
echo "--- server user, client user"
$W/peer server $W/s1.sock > $W/s1.out 2>&1 & sleep 1
$W/peer client $W/s1.sock; sleep 4; cat $W/s1.out; wait
echo "--- server root, client user (client pid shown above)"
sudo $W/peer server $W/s2.sock > $W/s2.out 2>&1 & sleep 1
$W/peer client $W/s2.sock; sleep 4; cat $W/s2.out
echo "--- server user, client root"
$W/peer server $W/s3.sock > $W/s3.out 2>&1 & sleep 1
sudo $W/peer client $W/s3.sock; sleep 4; cat $W/s3.out; wait

hdr "2a DSCL HIDDEN ROLE ACCOUNT"
NAME=_taskto-ci-spike
UID_NEW=""
for n in $(seq 300 399); do dscl . -search /Users UniqueID $n | grep -q . || { UID_NEW=$n; break; }; done
echo "first free 300-399: $UID_NEW"
echo "existing users with uid <500:"; dscl . -list /Users UniqueID | awk '$2<500' | sort -k2 -n | tr '\n' ';'; echo
S=$(date +%s)
tmo 60 sudo dscl . -create /Groups/$NAME; echo "create group exit=$?"
sudo dscl . -create /Groups/$NAME PrimaryGroupID $UID_NEW
sudo dscl . -create /Users/$NAME; echo "create user exit=$?"
sudo dscl . -create /Users/$NAME UniqueID $UID_NEW
sudo dscl . -create /Users/$NAME PrimaryGroupID $UID_NEW
sudo dscl . -create /Users/$NAME UserShell /usr/bin/false
sudo dscl . -create /Users/$NAME NFSHomeDirectory /var/empty
sudo dscl . -create /Users/$NAME RealName "taskto ci spike"
sudo dscl . -create /Users/$NAME IsHidden 1
sudo dscl . -create /Users/$NAME Password '*'
sudo dscl . -create /Users/$NAME Comment "install-id-123"
echo "RESULT dscl create took $(( $(date +%s) - S ))s with no prompt (sudo non-interactive, stdin closed)"
dscl . -read /Users/$NAME GeneratedUID UniqueID PrimaryGroupID UserShell NFSHomeDirectory IsHidden Comment 2>&1
dscl . -read /Groups/$NAME GeneratedUID PrimaryGroupID 2>&1
id $NAME
echo "--- group memberships"
dscl . -read /Groups/_lpoperator GroupMembership 2>&1
dscl . -search /Groups GroupMembership $NAME 2>&1 | head
dscl . -list /Groups PrimaryGroupID | awk '$2==100'
dseditgroup -o checkmember -m $NAME localaccounts 2>&1
dseditgroup -o checkmember -m $NAME _lpoperator 2>&1
sudo -l -U $NAME 2>&1 | tail -3
echo "--- run a process as the account"
sudo -u $NAME /usr/bin/id; echo "sudo -u exit=$?"
echo "--- login window list hidden?"; defaults read /Library/Preferences/com.apple.loginwindow 2>&1 | grep -iE "hide500|HiddenUsers" 
echo "--- launchd-started process as account (daemon with UserName)"
LP=/Library/LaunchDaemons/ai.taskto.spike.role.plist
sudo tee $LP >/dev/null <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>ai.taskto.spike.role</string>
<key>ProgramArguments</key><array><string>/bin/sh</string><string>-c</string><string>/usr/bin/id > /tmp/role.id 2>&amp;1</string></array>
<key>UserName</key><string>$NAME</string>
<key>RunAtLoad</key><true/>
</dict></plist>
PL
sudo chown root:wheel $LP; sudo chmod 644 $LP
sudo launchctl bootstrap system $LP; echo "bootstrap exit=$?"; sleep 3
echo "role daemon output: $(cat /tmp/role.id 2>&1)"
sudo launchctl bootout system/ai.taskto.spike.role; sudo rm -f $LP /tmp/role.id

hdr "2b SANDBOX-EXEC"
mkdir -p $W/secret; echo topsecret > $W/secret/f; chmod -R a+r $W/secret
cat > $W/p.sb <<SB
(version 1)
(allow default)
(deny file-read* (subpath "$W/secret"))
SB
sandbox-exec -f $W/p.sb /bin/cat $W/secret/f; echo "RESULT sandbox-exec deny read exit=$? (expect nonzero)"
sandbox-exec -f $W/p.sb /bin/echo allowed-other; echo "sandbox-exec allowed command exit=$?"
cat > $W/p2.sb <<SB
(version 1)
(allow default)
(deny file-read* (subpath "/Users") (subpath "/Volumes"))
SB
sandbox-exec -f $W/p2.sb /bin/ls /Users; echo "RESULT sandbox-exec deny /Users exit=$?"
sandbox-exec -f $W/p2.sb /bin/echo hi; echo "sandbox-exec with /Users deny, exec echo exit=$?"
echo "--- as role account via sudo -u + sandbox-exec"
sudo -u $NAME /usr/bin/sandbox-exec -f $W/p.sb /bin/cat $W/secret/f; echo "RESULT role+sandbox deny exit=$?"
echo "--- root dropping to role account under sandbox-exec"
sudo /usr/bin/sandbox-exec -f $W/p.sb /usr/bin/sudo -u $NAME /usr/bin/id; echo "root->sandbox->role exit=$?"
echo "--- real order of the design: root setuid to role account, then exec sandbox-exec (sudo -u does the same drop)"
sudo -u $NAME /usr/bin/sandbox-exec -f $W/p2.sb /bin/ls /Users; echo "RESULT role+sandbox deny /Users exit=$?"
sudo -u $NAME /usr/bin/sandbox-exec -f $W/p2.sb /usr/bin/id; echo "role+sandbox exec id exit=$?"
echo "--- root under sandbox exec id"
sudo /usr/bin/sandbox-exec -f $W/p.sb /usr/bin/id; echo "root under sandbox exit=$?"
echo "--- can a sandboxed child lift its sandbox / is nested sandbox allowed"
sandbox-exec -f $W/p.sb /usr/bin/sandbox-exec -f $W/p.sb /bin/echo nested; echo "nested sandbox-exec exit=$?"

hdr "2c DSCL DELETE"
GU=$(dscl . -read /Users/$NAME GeneratedUID | awk '{print $2}')
sudo dscl . -delete /Users/$NAME; echo "RESULT delete user exit=$?"
sudo dscl . -delete /Groups/$NAME; echo "RESULT delete group exit=$?"
dscl . -read /Users/$NAME 2>&1 | head -2
id $NAME 2>&1
echo "GeneratedUID read before delete: $GU"
dscl . -search /Users GeneratedUID $GU | grep -q . && echo "FAIL still present" || echo "PASS account gone"

hdr "3a HARDENED RUNTIME"
cp $W/protect $W/protect-plain
cp $W/protect $W/protect-rt
cp $W/protect $W/protect-rt-tka
echo "--- go linker default signature"
codesign -dvv $W/protect-plain 2>&1 | grep -E "Signature|flags|CodeDirectory"
$W/protect-plain status
codesign --force -s - -o runtime $W/protect-rt; echo "codesign runtime exit=$?"
codesign -dvv $W/protect-rt 2>&1 | grep -E "Signature|flags|CodeDirectory"
$W/protect-rt status
cat > $W/tka.plist <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>com.apple.security.get-task-allow</key><true/></dict></plist>
PL
codesign --force -s - -o runtime --entitlements $W/tka.plist $W/protect-rt-tka
codesign -d --entitlements - $W/protect-rt-tka 2>&1 | grep -i task
$W/protect-rt-tka status
echo "--- csops of another pid (the hello job), as user"
$W/hello & HP=$!; sleep 1
$W/protect-rt csops $HP; kill $HP

hdr "3b PT_DENY_ATTACH AND ATTACH"
echo "SIP: $(csrutil status 2>&1)"
for v in plain rt; do
  echo "--- variant $v (deny attach called)"
  $W/protect-$v deny > $W/deny-$v.out 2>&1 &
  sleep 2; cat $W/deny-$v.out
  P=$(awk '/READY/{print $2}' $W/deny-$v.out)
  echo "attach from same uid:"; $W/attach $P
  echo "attach from root:"; sudo $W/attach $P
  echo "lldb from same uid:"; tmo 30 lldb --batch -p $P -o "process status" -o detach 2>&1 | grep -viE "^$" | head -8
  echo "lldb from root:"; tmo 30 sudo lldb --batch -p $P -o "process status" -o detach 2>&1 | grep -viE "^$" | head -8
  kill $P 2>/dev/null
done
echo "--- control: never called PT_DENY_ATTACH, plain and runtime (no get-task-allow)"
cp $W/hello $W/hello-plain; cp $W/hello $W/hello-rt; codesign --force -s - -o runtime $W/hello-rt
$W/hello-plain & P1=$!; $W/hello-rt & P2=$!; sleep 1
for pp in "plain:$P1" "runtime:$P2"; do
  n=${pp%%:*}; P=${pp##*:}
  echo "$n same uid:"; $W/attach $P
  echo "$n root:"; sudo $W/attach $P
  echo "$n lldb same uid:"; tmo 30 lldb --batch -p $P -o "process status" -o detach 2>&1 | grep -viE "^$" | head -8
done
kill $P1 $P2

hdr "3c EXEC FROM A HELD FD"
$W/fdexec $W/hello-plain & FP=$!; sleep 2
pgrep -lf hello-plain; pkill -f hello-plain
echo "--- exec via /dev/fd of a script"
printf '#!/bin/sh\necho script-ran-via-devfd\n' > $W/s.sh; chmod +x $W/s.sh
$W/fdexec $W/s.sh
echo "--- exec via /dev/fd of a non-executable (mode 0600 owned by user) Mach-O"
cp $W/hello-plain $W/noexec; chmod 600 $W/noexec; ($W/fdexec $W/noexec & sleep 1; pkill -f noexec)
echo "--- fexecve symbol in libc?"
nm -g /usr/lib/system/libsystem_kernel.dylib 2>/dev/null | grep -i fexecve || echo "RESULT no fexecve symbol"
echo "--- /dev/fd/3 file type"
ls -l /dev/fd/3 3<$W/hello-plain
stat -f "%HT" /dev/fd/3 3<$W/hello-plain
echo "--- exec by path after fstat check, swap window test: replace file between check and exec"
cp $W/hello-plain $W/target; cp /bin/echo $W/other
echo "(documented in findings)"

hdr "DONE"
rm -rf $W
