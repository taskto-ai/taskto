# Spoken replies

A person can have an agent's reply read aloud, in their language, with the workspace's speech
engine. This is the text-to-speech counterpart of [dictation](dictation.md), built the same
way: settings per workspace, an admin-only change that is audited, and every outgoing call
through the egress policy ([docs/api.md](api.md#spoken-replies) has the routes).

## What is built

The server side: the settings, the hosted engine, the synthesis route and its limits. The
play button on messages, the "Voice" settings tab and the server's own voices (the `local`
engine below) are the next changes; until the local engine exists, a workspace on the
default `local` engine answers `speech_local_off`, and an admin can pick `api` or `off`.

## Engines

- **`local`**, the default: a voice made on the server, so nothing leaves it. Needs the
  operator's `speech_local` setting and a downloaded voice, never committed to the repository
  or the image.
- **`api`**: a hosted API that speaks OpenAI's `POST {base_url}/audio/speech`, with the
  workspace's key. Used only when an admin picks it: setting a key doesn't switch to it.
  The request holds `model`, `voice`, `input` and `response_format: "wav"`, and an answer that
  isn't WAV audio, or is over 32 MiB, is refused.
- **`off`**: no spoken replies in the workspace.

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
