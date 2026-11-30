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

- **`local`**, the default: a voice made on the server, so nothing leaves it. The operator's
  `speech_local` setting (`supertonic`, the default, or `off`) chooses it; with `off` there is
  no local engine and a workspace on it answers `speech_local_off`. See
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
Nothing but those pinned URLs is ever fetched: no setting, text or reply picks one.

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
  the pinned layout and every file is there: it is checked again before each run, and a missing
  file is downloaded again, never run.
- **The process.** One job at a time (a waiting one ends with its request), as a child process in its
  own group with a clean environment and its own temporary directory, killed at the 60 second
  bound. The reply goes after `--`, so no text can be an option; it is a command-line argument, the
  only way the runtime takes text, so [install.md](install.md#spoken-replies) says how to hide it on a shared host. Its audio must be WAV and
  at most 32 MiB. The runtime's error text never carries the reply into a log.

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
and a code block becomes "code omitted" in the person's language. A reply that is longer
than 4000 characters once plain is refused (`speech_reply_too_long`) for now; reading longer
replies in pieces is a later change.

## Limits

One synthesis per person at a time, at most 4 on the server at once, and 60 seconds for each (the API call's own limit and the whole synthesis's).
More is answered `429` (`speech_busy`, `speech_server_busy`).

## The key

The API key is sealed with the server's key, bound to the workspace and the column, and
write-only: the API says `"set"` or `"not set"`. The audit event records whether the key
changed, never the key. Changing the endpoint's host needs the key sent again.
