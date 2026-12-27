package main

func (d *desktop) signInWithBrowser() {
	for server := d.taskto.shows(); server != "" && d.signIn.begin(server) != nil; server = d.taskto.shows() {
		if !d.asksToSignInAgain() {
			return
		}
	}
}

func (d *desktop) asksToSignInAgain() bool {
	if !d.quit.question.begin() {
		return false
	}
	defer d.quit.question.finish()
	w := d.tray.words
	return askPerson(w.say("sign_in_title"), w.say("sign_in_failed"), w.say("try_again"), w.say("cancel"))
}
