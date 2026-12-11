# Bearer clients and tool behaviour

Use a distinct agent key for each client. For Grok or another hosted client that supports headers, use a remote HTTPS endpoint ending in `/mcp` and set `Authorization` to `Bearer <agent-key>`. Keep the key out of the URL. A local editor may use Streamable HTTP directly on loopback. Managed mode handles stateless JSON-RPC POST requests, one request per body. It does not expose a public pairing tool or a separate resources interface.

## Reading

Start with `get_status` when troubleshooting. Cached queries work offline. For normal use, call `list_messages` directly. It returns JSON in the text result, with IDs, UTC timestamps, sender information, edits, revocations and filenames where known. Use `next_cursor` as `cursor` with the same filters to read older messages. Time bounds are exclusive. Context defaults off. Explicit context is deduplicated within each page and can include extra messages outside the filter.

Use `get_message` with the exact chat_jid and message_id to follow up an event. Use `wait_for_messages` to listen from now. Save the returned cursor after processing the batch and pass it to the next call. Use a separate cursor for every filter and consumer. A wait cursor is independent of the search cursor. Process `more` immediately. Pick a wait timeout shorter than the proxy deadline. The live inbox keeps up to 30 days, subject to message retention. After a longer gap reconcile with search. Reads never clear unread badges by default.

## Sending

Supply a recipient as international digits or an exact WhatsApp chat JID. Write @ followed by phone digits to mention someone. Use `send_reply` for quoted replies. Use `send_file` with one of `media_base64` (up to 16 MiB decoded) and `media_url` (public HTTP or HTTPS, up to 100 MiB). Include a filename and extension. WhatsApp and clients may apply tighter limits. Managed mode rejects server-local source and output paths.

Use a unique `request_id` per intended send. Keep that ID stable across retries. Without one, identical arguments on the same agent deduplicate for ten minutes. IDs bind to the original tool and arguments. New IDs deliberately allow repeated messages. After any timeout, use `get_send_status` with the same ID.

| Outcome | Meaning |
| --- | --- |
| sent | WhatsApp accepted the send. Any observed delivery and read receipts appear separately. A group receipt can reflect just one recipient. |
| dispatching or uncertain | Check the chat before acting. Automatic replay is blocked. |
| failed | Preflight failed. Resolve the cause before trying again. |
| rate_limited | Wait for retry_after_seconds and reuse the ID. |
| refused | Check agent permissions or a conflicting request ID. |

The default limiter is shared by the process. It spaces sends by 45 seconds with a 30-per-hour cap, or 90 seconds and 15 per hour for unknown recipients. Windows reset at restart. Managed clients cannot override it with a header.

## Attachments

For voice notes use `send_file` with an Ogg Opus recording named `voice.ogg`. The server validates duration and prepares a waveform before upload. Convert other formats locally first. Use a JPEG or PNG filename for images and the original filename for documents.

Use `download_media` for small inline images and audio. For documents and larger attachments use `read_attachment` with chat_jid, message_id and offset zero. Decode each base64 chunk separately and concatenate the decoded bytes. Advance by next_offset until eof. Each chunk is at most 256 KiB. A remote agent needs a client capable of assembling bytes. Downloads may ask the linked phone to refresh an expired link. Old or unavailable media may fail to download. No public file URLs are created.
