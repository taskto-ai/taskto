# Spoken replies

A person can have an agent's reply read aloud, in their language, with the workspace's speech
engine. This is the text-to-speech counterpart of [dictation](dictation.md), built the same
way: settings per workspace, an admin-only change that is audited, and every outgoing call
through the egress policy ([docs/api.md](api.md#spoken-replies) has the routes).

## What is built

The server side: the settings, the hosted engine, the local engine, the synthesis route and its
limits. The play button on messages, the "Voice" settings tab and reading long replies in
pieces are the next changes.

## Engines

- **`local`**, the default engine of a workspace: a voice made on the server, so nothing leaves
  it. It exists only when the operator opts in: the `speech_local` setting is `off` by default
  (the voice's weights have a licence that limits some uses, which is the operator's to accept)
  and `supertonic` turns it on. With `off` there is no local engine and a workspace on it
  answers `speech_local_off`, until an admin picks another engine. See
  [The local voice](#the-local-voice).
- **`api`**: a hosted API that speaks OpenAI's `POST {base_url}/audio/speech`, with the
  workspace's key. Used only when an admin picks it: setting a key doesn't switch to it.
  The request holds `model`, `voice`, `input` and `response_format: "wav"`, and an answer that
  isn't WAV audio, or is over 32 MiB, is refused.
- **`off`**: no spoken replies in the workspace.

## The local voice

`sherpa-onnx-offline-tts` 2.0.2 (Apache-2.0, with ONNX Runtime, MIT) runs Supertonic 3 (Supertone
Inc., int8, 128 MB): one model, one voice, 31 languages, among them English and Portuguese. Both
are downloaded on first use, never in the repository or the image, into `speech_cache` (default
`<data>/cache/speech`), each pinned to a release URL and a sha256 (`internal/speech/manifest.go`).
Nothing but those pinned URLs is ever fetched: no setting, text or reply picks one. The download
goes through the egress policy of the workspace's provider endpoints
(`-provider-egress-workspace`): every connection is checked, a restricted policy has to allow
`github.com` and `release-assets.githubusercontent.com`, and a redirect is followed only to a host
the manifest names for that file (the release's own host and GitHub's asset host), so a pinned
URL can't send the download anywhere else.

- **From the settings route and the screen.** An operator changes `speech_local` on Server admin → Server
  settings (its choice lists the voice and *Off*, each with its size and state, as the dictation model's does) or with
  `PATCH /api/workspaces/{workspace}/server-settings`, unless the host pins it, and
  the save applies to the next request. It follows the same rules as the dictation model
  ([dictation.md](dictation.md#the-local-model-from-the-screen)): choosing `supertonic` starts the pinned,
  sha256-checked download once (the server keeps one engine for the voice for as long as it runs, so choosing
  it again, `off` and then it again, or any other save never starts a second one); `off` removes nothing and
  leaves a running download alone; a saved choice whose download was unfinished resumes at the next start; the
  settings list says the voice's size for this platform and its state, and shows an unsupported build as
  unavailable with the platform. <a id="the-local-voice-from-the-screen"></a>
- **Why not Piper voices.** The first plan was Piper voices. sherpa-onnx 2.0 dropped the
  espeak-ng phonemizer that they need (`--vits-data-dir` is ignored), so the runtime can't speak
  them; Supertonic needs no phonemizer and no GPL data.
- **Licence.** The weights are under OpenRAIL-M, which limits some uses; the operator should read
  it (it is in the credits, and the file is kept beside the model). The code is MIT.
- **Language.** The reply's language (the person's, unless the request names one) picks the
  voice's language by its first subtag. A language the model has none for is `422`
  `speech_language_unsupported`, before anything is downloaded.
- **States.** `not_downloaded`, `downloading`, `ready`, `failed` and `unavailable` (no build for
  this platform: Linux x64 and arm64 and macOS arm64 have one). The first play starts the
  download and answers `503` `speech_local_downloading` with the percent; a failed download is
  tried again by the next play. An install is ready only when its marker, written last, matches
  the pinned layout. The marker holds the size and sha256 of every installed file, taken from the
  archives after their pinned hashes matched. Before the files are used, each is checked against
  it: its size and sha256 once per process start, and again whenever its size or modification time
  changes. A file that is missing or doesn't match puts the install back to `not_downloaded`, is
  downloaded again and is never run.
- **The process.** One job at a time (a waiting one ends with its request), as a child process in its
  own group with a clean environment and its own temporary directory, killed at the 60 second
  bound. It is never started by a server running as root (the same rule as the agent sidecar and
  the local CLI workers: run the server as an ordinary user, as the container image does), and on
  Linux it starts with `no_new_privs`. The reply is written into that directory as a file only the
  server's user can read, and the file is removed when the job ends. The child reads the file and calls
  the pinned sherpa-onnx library. The reply is not an argument of that process, or of any process it
  starts: the library's own command-line program reads text only from its arguments, so it is not the
  process that speaks. Its audio must be WAV and
  at most 32 MiB. A failure is the child's exit status only: its error output is
  discarded, because it can quote the reply, so it is in no error and no log.

## What is sent to an engine

Only the text of the one reply the person asked to hear. The request names a conversation,
an entry and the message's place in it, never text: the server reads the reply itself, for
the person who asked, and only if that person can read the conversation at that moment (its
owner, or a member it is shared with). It checks again after the engine answers, and sends
no audio if access ended or the reply changed meanwhile. The settings are read again just
before the engine is called and compared in full (engine, endpoint, model, voice, key) with
what the engine was built from: if an admin changed them, nothing is sent to the old endpoint,
and the answer is `speech_off` (or `speech_local_off`) when speech is now off, otherwise
`409` `speech_settings_changed`. That read and the engine call after it
happen under a lock that a settings change takes too, so a change waits for the replies being
made under the old settings (up to 60 seconds, the bound on one reply) and nothing reaches the
old endpoint once the change has returned. A request still reading its body holds nothing.
Only the agent's own words are read, never a tool's output.

The text is made plain first: Markdown marks are dropped, links and images keep their words,
a code block becomes "code omitted", a drawing (an SVG, in a fence or not) "drawing omitted", a page (a closed `html` fence or a whole HTML document) "page omitted", in the person's language, also in a list or a quote. A chart or a table the chat draws ([the format](architecture.md#charts-numbers-and-tables-in-a-reply)) is said with its title ("chart omitted: Sales"), and numbers are read ("Today: Orders 12"), with dates in words ("September 1, 2026"); one that isn't valid is code. Where a drawing was cut, the words after it are read. A link reference (`[1]: https://…`), which the chat doesn't show, isn't read. Long replies are read in order in parts of at most 4000 characters, preferring paragraph boundaries. Each part is selected by the server from the authorized reply and checked again after synthesis. A fingerprint binds the parts to the same reply; a changed reply stops playback.

For a pending CLI permission question, the conversation owner can request speech using the
question's ID. Local synthesis reads the tool name and input. With hosted synthesis, the
provider receives a fixed notice asking the owner to review the details and respond in the
conversation. The tool name and input stay in Taskto. The server verifies that the same
question is still pending before synthesis and again before releasing the audio.

## Limits

One synthesis per person at a time, at most 4 on the server at once, and 60 seconds for each (the API call's own limit and the whole synthesis's).
More is answered `429` (`speech_busy`, `speech_server_busy`).

## The key

The API key is sealed with the server's key, bound to the workspace and the column, and
write-only: the API says `"set"` or `"not set"`. The audit event records whether the key
changed, never the key. Changing the endpoint's host needs the key sent again.

Voice mode is the header's microphone. Its panel sits in the composer's column, directly above
the message box, and not in the pinned notices box, so a permission question or a notice is
never hidden by it. While it listens it shows the elapsed time out of the longest recording
(the same clock as the message box's dictation, `RecordingClock`). The buttons depend on the
state: Record voice message; Finish recording and Discard; Send message, Add more and Discard
(Add more records again and adds to the text, and saying “send” sends it); Retry send and
Discard; Stop waiting while the reply is looked for; Stop playback while it plays. The engine's
privacy sentence is a quiet footnote under the buttons in every state. The microphone in the
message box stays a separate entry that dictates into the box.

Voice mode waits up to five minutes for the reply to the confirmed submission and plays
that reply through the same player as the transcript. If the wait expires, play the reply
from the transcript when it is ready. After playback finishes, it opens the microphone again when
posting is allowed. Closing voice mode, changing sessions or conversations, or stopping
playback cancels the loop. A reply with no spoken text or a playback failure leaves the
microphone closed until the person starts it again. Permission prompts are not answered by
voice.

When a CLI permission is pending, voice mode stops recording and reply playback and
reads the question. Local speech can include the question details; hosted speech receives
only a generic notice. Use the existing Allow or Deny button to answer. Voice confirmation
and microphone reopening wait until the question is gone. A reply found during that wait
stays queued until the permission is answered or the voice session ends.

To smoke-test this manually, enable dictation and speech, start voice mode and ask a CLI
agent to perform an action that requires permission. Check that recording stops, the
prompt is spoken once, and neither saying “send” nor waiting answers it. Use Allow or
Deny, then check that the submitted reply plays and listening resumes when the turn ends.
Repeat while a reply is playing, replace the question, and close the panel or change
conversations while the prompt plays; the previous audio should stop each time.
