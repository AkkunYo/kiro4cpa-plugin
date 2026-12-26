# kiro4cpa-plugin

English | [中文](./README.md)

A Kiro provider plugin for [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) (CPA) v8. It loads as a native c-shared plugin, connects Kiro accounts to CPA, and serves Claude Messages and [OI] Chat Completions / Responses.

> Unofficial project, not affiliated with AWS or Kiro. Follow Kiro's terms of service.

## Features

The protocol reference for v1.0.11 is [kiro.rs v0.9.11](https://github.com/ZyphrZero/kiro.rs/releases/tag/v0.9.11). Model queries use the configured Kiro IDE version; quota queries retry with that version when the compatibility version is rejected as obsolete. Claude Code ToolSearch references survive history replay. Incompatible call IDs and their results receive the same mapping; orphaned and duplicate results are omitted. Native reasoning and signature handling were introduced against the v0.9.9 baseline.

Upgrades default to the `kiro.dev` runtime and management endpoints. Set `api_domain: amazonaws` to keep using the AWS endpoints without signing in again. Routing was verified with synthetic requests; live-account inference, permissions and signature acceptance on the new domain were not tested.

- Pick a sign-in method in the browser: Builder ID, Google / GitHub, IAM Identity Center, or import a refresh token / API key
- Credential types: Social (Google / GitHub), IdC (Builder ID / IAM Identity Center), External IdP (Entra ID and similar), API Key
- Reads the account email after sign-in and names the credential file after the account; signing in to the same account again overwrites that file instead of adding a duplicate
- Refreshes the access token automatically; on an auth failure a request forces one refresh and retries, and the result is written back to the credential file
- Caches the account's available models on refresh and includes Kiro's rate information in model descriptions. Temporary failures retain a matching cache. Ordinary accounts without a cache use the built-in list.
- Streaming / non-streaming, extended thinking, tool use, image input (jpeg / png / gif / webp)
- Streaming and buffered responses preserve upstream cache reads and writes. Each reported counter updates independently. Missing or null values keep the previous count, and an explicit zero resets it.
- Reports actual credits to CPA once per completed request by summing valid Kiro `meteringEvent` charges. Explicit zero is preserved. Missing charges are never estimated.
- Reports Kiro usage through CPA's QuotaProvider; free-trial and bonus credit count only while active
- The global `oauth-excluded-models` list applies to every account; an account's own list adds to it
- An account Kiro rejects with 403 `User is not authorized to make this call` is disabled automatically, with the reason in its note
- Upstream errors go to CPA by status code: 401 / 402 / 403 / 429 trigger cooling and account switching, 5xx is reported as a retryable 502
- Paces each credential and remembers the monthly limit and suspension Kiro reports, so it stops retrying the same account

The plugin implements only the Claude Messages executor; CPA converts [OI] formats itself.

### Reading cost information

Version 1.0.19 uses the CPA v8.1.38 SDK. Hosts supporting `UsageMeasurements` record `kiro4cpa:credits`. Visibility depends on panel support for that field. Older hosts can ignore the additional measurement.

If Kiro never reports an output token count, the plugin estimates it from the response. If the uncached input count is missing, it subtracts reported cache reads and writes from the local prompt estimate, with a floor of zero. Explicit zeros are preserved. These estimates do not affect the credits reported from Kiro metering events.

The next successful model refresh stores Kiro's `rateMultiplier` and `rateUnit` in the account catalogue. A description such as `1.3× Credit` shows the advertised multiplier. Actual per-request cost comes from Kiro's metering events.

## Build

Requires Go 1.26.10 or later and cgo. The project toolchain is Go 1.26.12.

```bash
make test                # unit tests
make build-linux-docker  # cross-compile bin/linux/amd64/kiro4cpa.so with Docker
make build-darwin        # build bin/darwin/arm64/kiro4cpa.dylib locally (needs working Xcode Command Line Tools)
```

`build-linux-docker` cross-compiles with `gcc-x86-64-linux-gnu` inside `golang:1.26-bookworm`; the result requires glibc ≥ 2.34.

The library file name decides the plugin ID and version CPA registers, so deploy it as `kiro4cpa-v<version>.so` (or `.dylib` / `.dll`). A bare `kiro4cpa.so` registers the plugin ID `kiro4cpa` without a version. See [CONTRIBUTING.md](CONTRIBUTING.md) for the development, testing and release flow.

## Install

### From the plugin store

Search for **Kiro OAuth** (ID `kiro4cpa`) in the CPA management panel's plugin store and install it; the store downloads the package for the current OS and architecture.

If the store does not list it yet, add this repository as a store source in CPA's `config.yaml`:

```yaml
plugins:
  enabled: true
  store-sources:
    - "https://raw.githubusercontent.com/AkkunYo/kiro4cpa-plugin/main/registry.json"
```

### Manual install

Download `kiro4cpa_<version>_<os>_<arch>.zip` for your platform from [Releases](https://github.com/AkkunYo/kiro4cpa-plugin/releases), verify it against `checksums.txt`, and unzip it.

1. Put the library in CPA's plugin directory (by default `plugins/` under CPA's working directory), in a per-platform subdirectory:

   ```
   plugins/linux/amd64/kiro4cpa.so
   ```

2. Enable the plugin in CPA's `config.yaml`:

   ```yaml
   plugins:
     enabled: true
     configs:
       kiro4cpa:
         enabled: true
         # All of the following are optional; defaults in parentheses
         # api_domain: kiro           # kiro (default) or amazonaws (legacy)
         # quota_language: en         # quota and sign-in hints, zh-CN (default), zh-TW or en
         # image_resize: false        # enable local lossy compression of large images
         # default_region: us-east-1   # used when the credential has no apiRegion and no region in profileArn
         # client_version: 1.6.42      # Kiro IDE version reported in the User-Agent
         # os_version: darwin#24.6.0
         # node_version: 22.22.0
         # min_token_interval: 1s
         # max_token_interval: 2s
         # suspend_cooldown: 1h
   ```

3. Restart CPA. `plugin registered plugin_id=kiro4cpa` in the log means it loaded.

The sign-in page follows the panel language. CPA does not send a locale with quota requests. To show English quota labels and messages for all users, set `quota_language: en` and reload the plugin configuration. The default is Simplified Chinese (`zh-CN`). Traditional Chinese (`zh-TW`) is also available. Usage values, reset times and plan names do not change.

The source defaults to `api_domain: kiro`: inference uses `runtime.<region>.kiro.dev`; models, quotas and login identity queries use `management.<region>.kiro.dev`. Prefer `us-east-1` or `eu-central-1`. Existing `apiRegion`, Profile ARN and auth-region precedence is preserved; other regions depend on upstream availability. Token refresh endpoints are unaffected.

To roll back after upgrading, set `api_domain: amazonaws` in the plugin configuration above and reload it or restart CPA. Inference and management then use `q.<region>.amazonaws.com`. Regional retries stay within the selected domain family. Stored model catalogues carry their source domain: another domain's catalogue, including a response arriving after a switch, is ignored during model registration and scheduled for refresh when credentials are parsed again. Switching does not delete or rewrite existing Profile ARNs or credentials.

## Placing credential files by hand

Signing in or importing through the web sign-in page below is usually simpler. For bulk migration or scripting, each account can also be one JSON file in CPA's `auth-dir`, with `"type": "kiro4cpa"` at the top level:

```json
{
  "type": "kiro4cpa",
  "authMethod": "social",
  "refreshToken": "<refresh-token>",
  "region": "us-east-1"
}
```

| authMethod | Required fields |
|---|---|
| `social` | `refreshToken` |
| `idc` (also accepts `builder-id`, `iam`) | `refreshToken`, `clientId`, `clientSecret` |
| `external_idp` (also accepts `azuread`, `entra`) | `refreshToken`, `clientId`, `tokenEndpoint` (https) |
| `api_key` | `kiroApiKey` |

Optional fields: `accessToken`, `expiresAt`, `profileArn`, `authRegion`, `apiRegion`, `machineId`, `email`. CPA schedules a refresh on load for enabled accounts without an `accessToken`.

- kiro.rs's `credentials.json` is an array, which CPA cannot read. Store each element as its own file and add the `type` field.
- Refreshed tokens and the model list are written back to the same file. That file is equivalent to an account password: restrict its permissions and never commit it.

### Restoring authorization

When a scheduled refresh returns an explicit `invalid_grant` or AWS `InvalidGrantException`, the plugin disables that account. If the note is empty, it adds sign-in instructions in the language set by `quota_language`. It preserves existing notes. A mention in an error description, a rate limit or a temporary server error does not trigger this rule. Reloading a disabled account defers its next refresh for 24 hours.

Sign in to the same account again from the official panel's OAuth login page or import fresh credentials. A successful refresh clears the plugin's own hint. If the account remains disabled, verify the credentials and enable it manually.

## Image input and token estimates

`count_tokens` reads image headers in messages and tool results. It estimates one token per 750 pixels after proportionally capping the long side at 1,568 pixels, with a minimum of one token. An unreadable header contributes an estimated 1,600 tokens. Local estimates during execution reflect the dimensions sent to Kiro. Reported usage takes precedence and actual credits still come from Kiro metering events.

The plugin sends original images by default. If a large image triggers `CONTENT_LENGTH_EXCEEDS_THRESHOLD`, set `plugins.configs.kiro4cpa.image_resize: true` and reload the configuration. For static JPEG, PNG and WebP images exceeding 1,568 pixels on the long side or 400,000 Base64 characters, the plugin tries local JPEG compression. It replaces the original only when the result is smaller and meets both limits. Lossy compression can affect small text and fine details. Repeated images share a result only within the same request.

GIFs, animations, images with transparency or EXIF metadata and undecodable inputs pass through unchanged. Processing is limited to 8 MiB of Base64, 8,192 pixels per side and 12 megapixels per image. Each request can process up to eight distinct images totalling at most 24 megapixels. Images beyond those limits pass through unchanged and Kiro may still reject the request.

## Models

`/v1/models` lists Kiro's own model IDs, for example `claude-sonnet-4.5`, `claude-haiku-4.5`, `auto`. To use other spellings, configure an alias with CPA's `oauth-model-alias` under the channel name `kiro4cpa`:

```yaml
oauth-model-alias:
  kiro4cpa:
    - name: claude-sonnet-4.5
      alias: claude-sonnet-4-5
      fork: true   # keep the original ID as well
```

Account model exclusions accept original IDs, configured CPA aliases and `*` wildcards. Selecting `claude-sonnet-4-5` in the official panel excludes its underlying `claude-sonnet-4.5` from that account before registration; other accounts remain eligible. Excluding an alias disables the underlying model and all its aliases for that account. Account alias definitions override provider definitions with the same alias. Global and account exclusions are additive; clearing an account rule restores models not globally excluded.

## Quota

The plugin implements CPA's QuotaProvider, so an account's Kiro quota can be queried through CPA's management API:

```
GET /v0/management/plugins/kiro4cpa/quota?auth_index=<auth-index>
```

Whether a panel shows the quota depends on whether it supports plugin QuotaProviders. The official [Cli-Proxy-API-Management-Center](https://github.com/router-for-me/Cli-Proxy-API-Management-Center) does; some third-party panels only know built-in providers and will not show it.

## Request pacing

CPA fails over between credentials on its own, but concurrent requests on one credential still trip Kiro's upstream limits. The plugin paces each credential and remembers the conditions Kiro reports that last longer than one request:

```yaml
plugins:
  configs:
    kiro4cpa:
      min_token_interval: 1s   # minimum gap between two requests of one credential
      max_token_interval: 2s   # upper bound of the gap, and of the queued wait
      suspend_cooldown: 1h     # how long a suspended credential stays out of rotation
```

Behaviour:

- The gap is drawn between `min_token_interval` and `max_token_interval` with ±30% jitter, so parallel instances do not fire together
- Concurrent requests queue up to `max_token_interval`; anything past that is refused with 429 so CPA can fail over instead of waiting
- Queued requests recheck the cooldown just before sending. If the account has entered cooldown, the plugin returns the corresponding 402 or 403 so CPA can fail over without contacting Kiro again.
- A 402 (monthly limit) parks the credential until the first UTC midnight after the request was sent. A delayed 402 arriving after that boundary cannot add another day of cooldown.
- A 403 carrying `SUSPENDED` or `User is not authorized to make this call` takes it out for `suspend_cooldown`
- When an HTTP 200 response has a `CONTENT_FILTERED` refusal with the explicit explanation `Your access to this model is restricted`, the plugin returns the original refusal without replaying the request. It remembers the restriction in memory for 15 minutes for that credential and resolved model only. Aliases of the same model share the cooldown. Ordinary content refusals do not trigger it.
- Claude Messages exposes filtered refusal details in `stop_details` for non-streaming replies and `delta.stop_details` in the streaming `message_delta` event. The category for an explicit model restriction is `model_access_restricted`. The plugin only sends known categories and fixed explanations. It replaces unknown text with a generic message and omits missing or malformed details.
- For streaming `/v1/responses`, CPA v8.1.38 includes the details in `response.error` on the `response.incomplete` event. CPA v8.1.37 only reports the `content_filter` reason. Both versions retain the `incomplete` status.
- If CPA selects that pair again during the cooldown, the plugin returns `404 model_not_found` with the remaining seconds so CPA can choose another credential. Older hosts may ignore the retry hint and apply their own cooldown.
- A credential file with `"disable_cooling": true` opts out of these plugin checks. CPA's own cooldown still applies.

For overlapping requests on the same account, the plugin uses dispatch order to resolve cooldown updates. A late response from an earlier request cannot overwrite a newer confirmed result. Both streaming and buffered responses must pass validation before they count as a success. Each caller still receives its own result. CPA handles credential selection, failover and 429 backoff.

## Web sign-in

On the panel's sign-in page, clicking the Kiro login opens the plugin's sign-in page `/v0/resource/plugins/kiro4cpa/connect` in a new tab, where you pick a method:

| Method | Description |
|---|---|
| Builder ID | AWS device authorization. Open the AWS page, enter the email, confirm the code |
| Google / GitHub | Open the Kiro sign-in page and choose Google or GitHub. After signing in the browser lands on an unreachable `127.0.0.1:3128` page; paste the full address back into the sign-in page |
| IAM Identity Center | Enter `https://<directory>.awsapps.com/start` and the region, then follow AWS device authorization |
| Import credentials | Import an existing refresh token or API key directly, see below |

The panel picks up the result automatically and CPA saves the credential.

Choose one of four credential types when importing.

| Credential type | Fields | Where to find them |
|---|---|---|
| Social Refresh Token (Google / GitHub) | Refresh Token, Region | `refreshToken` in a Kiro IDE or kiro.rs credential |
| Builder ID Refresh Token | Refresh Token, Client ID, Client Secret, Region | `refreshToken` in the AWS SSO cache (`~/.aws/sso/cache/`), and `clientId` / `clientSecret` from the client registration file in the same directory |
| IAM Identity Center Refresh Token (enterprise SSO) | Same as Builder ID, plus optional Profile ARN | Enterprise SSO cache and the corresponding client registration file |
| Kiro API Key | API Key | An API key generated in the Kiro console |

Enterprise sign-in and import look up a missing `profileArn` in both US East and Frankfurt. Only a unique profile is selected automatically. For multiple profiles or lookup failures, specify a Profile ARN during import. Keep Region set to the sign-in region. Existing enterprise credentials retry discovery at the next token refresh. Reimport enterprise accounts previously identified as Builder ID under IAM Identity Center.

During enterprise import, the plugin checks the selected Profile ARN against the usage endpoint in its region. If Kiro rejects the ARN, check the ARN and the account assignment. If verification is temporarily unavailable, check quota in the panel later. CPA can still save the credential to preserve a rotated token. Check both the verification result and the save status.

Enterprise accounts with an assigned Profile ARN query quota and models only in that profile's region, retaining the ARN on retries. The catalogue is bound to the profile and API domain. After upgrading, CPA schedules a refresh when it parses a credential with an older, unbound catalogue. Models may be unavailable until that refresh succeeds. If the model endpoint explicitly rejects an ARN, the plugin stops publishing its models until a later successful refresh. Token renewal still uses the original sign-in region.

Region defaults to `us-east-1`. Import validates required fields, then tries OAuth token refresh or an API Key quota lookup. The page distinguishes valid, invalid and temporarily unverified credentials. Failed validation still allows CPA to receive the credential; confirm the final save and account state in the management panel. An unavailable account email does not prevent import.

The sign-in page talks to CPA's management API and needs the management key. If "Remember password" was ticked when signing into the panel and both are opened from the same address, the page reads the key the panel saved; otherwise it asks for it and does not store it.

Credential files are named `kiro4cpa-<method>-<email>.json`, for example `kiro4cpa-google-user@example.com.json`. When the email is unavailable a hash of the account ID is used, and signing in again with the same account overwrites the file.

## Known limitations

- Builder ID, Google and GitHub sign-in are tested end to end; IAM Identity Center, External IdP and API Key are implemented to spec
- Released binaries cover linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 and windows/amd64; only linux/amd64 and darwin/arm64 have been exercised end to end

## Acknowledgements

Protocol details were informed by these MIT projects; see [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES) for their copyright notices:

- [hank9999/kiro.rs](https://github.com/hank9999/kiro.rs), [ZyphrZero/kiro.rs](https://github.com/ZyphrZero/kiro.rs)
- [xiaokui-dev/cliproxyapi-kiro-plugin](https://github.com/xiaokui-dev/cliproxyapi-kiro-plugin)
- [nguyenha935/kiro-cpa-plugin](https://github.com/nguyenha935/kiro-cpa-plugin)

## License

[MIT](LICENSE)

## Recovery and compatibility

- Refreshes and plugin credential writes are serialized per account; CPA persists scheduled refresh responses separately. Failed plugin writes retain the rotated tokens and are retried by later requests. The coordinator retains at most 64 old credential fingerprints; snapshots older than retained history fail instead of spending a retired refresh token again. This process-local cache does not replace durable storage by CPA.
- Malformed, corrupt and truncated upstream event streams fail explicitly rather than returning a successful incomplete answer. Tool arguments are accumulated per call ID, including interleaved fragments and late names. Output blocks are serialized for CPA Responses compatibility; the first tool still streams immediately. Invalid JSON, non-object arguments and nonempty input missing its stop event fail without a normal `message_stop`; no-argument calls may omit the stop event.
- Streaming and non-streaming share completion rules for upstream truncation, context limits and refusals. Thinking-only output does not imply truncation. Refusal during tool output aborts the response. HTTP error bodies are accumulated within a size limit before classification so split token-expiry messages still trigger refresh.
- Consecutive trailing user messages form one current turn, preserving images and tool results without inserting a fictitious assistant “OK”. Tool descriptions retain client instructions without forced Write/Edit chunking or suppressed progress reports; Kiro name/description limits and schema normalization still apply.
- Tool-only and reasoning-only assistant turns keep `"content":""` so GPT does not echo placeholder spaces before later tool calls.
- Claude models use the `output_config.effort` levels Kiro advertises for the current account and API domain. The plugin registers them with CPA through `Thinking.Levels` after the next successful catalogue refresh. Missing or unusable levels fall back to the static rules. For an unsupported request, the plugin uses the highest available level at or below it, or the lowest level if all are higher.
- Explicit effort overrides budget-derived effort. Explicitly disabled thinking takes precedence over both. Opus 4.6 receives native fields only for explicitly adaptive requests. GPT 5.6 sol/terra/luna and Grok 4.7 use `reasoning.effort` (Grok maps `max` to `xhigh`). Upstream token usage wins. Local output estimates accumulate characters before rounding, independent of fragment count.
- Requests sending native effort omit duplicate thinking prompt controls. Legacy models and Opus 4.6 enabled mode retain their prompt path. Disabled thinking never becomes ordinary text, including reasoning-only responses.
- History reasoning uses a separate `reasoningContent` union. Each merged assistant turn can replay one signed, non-placeholder thinking block or one valid Base64 redacted block. Multiple or unverifiable blocks are omitted without losing text or tools. An explicit HTTP 400 `THINKING_SIGNATURE_INVALID` strips only history reasoning and retries once, sharing the existing retry budget with token recovery. This has local protocol coverage; real upstream acceptance of history signatures has not been tested.

- Reloading the login page restores the method, authorization link and device code. Authentication errors stop polling until the management key is explicitly corrected; three consecutive network failures also pause polling. Failed or expired authorization requires starting a new Kiro login from the management panel.
- Imports attempt OAuth refresh or an API Key quota lookup and distinguish valid, invalid and unverified credentials. Invalid or unverified credentials can still be handed to CPA. Keep the original panel open and confirm the final save there; the plugin page cannot acknowledge the host's durable save.
- Quota summaries use Credit and include query time, exhaustion state and the upstream reset time. Authentication and lookup errors are not represented as zero quota.
- The converter handles messages, tool definitions/results, Base64 images and thinking. It does not forward or enforce `max_tokens`, `temperature`, `top_p`, `top_k`, `stop_sequences`, `tool_choice` or structured output schemas. Trailing assistant prefill and unsupported content types such as image URLs and documents are omitted.
