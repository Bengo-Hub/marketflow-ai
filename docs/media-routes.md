# Media route models

Last updated 2026-12-24.

I keep the model behind each media tier in platform settings, not in code. The owner sets them on Platform > Providers, on the fal.ai and ElevenLabs cards. They live in the platform ProviderSetting `media/routes`, one key per tier, and marketflow-api merges each save into that row (`PATCH /api/v1/admin/providers/media-routes`).

Code: `internal/media/route_models.go` (keys, checks, how each route reads its model), `internal/media/fal_catalog.go` (fal's model list), `internal/app/media.go` (`mediaRouteModelSource`).

## Keys and defaults

A key that is not set runs the default, so the defaults are the routes as they were before this change. The one exception is the fal voice fallback, which moved from `fal-ai/elevenlabs/tts/eleven-v3` (USD 0.10 per 1,000 characters) to ElevenLabs v4 on fal.

| Key | Route it sets | Default |
|---|---|---|
| `media.route.poster_premium` | `fal/nano-banana-pro` | `fal-ai/nano-banana-pro` (its `/edit` sibling with photos) |
| `media.route.poster_standard` | `fal/seedream-v5-lite` | `bytedance/seedream/v5.5/text-to-image`, and `bytedance/seedream/v5/lite/edit` with photos |
| `media.route.video_premium` | `fal/kling-v3-pro` | `fal-ai/kling-video/v3/pro/image-to-video` |
| `media.route.video_standard` | `fal/hailuo-2.3-fast` | `fal-ai/minimax/hailuo-2.3-fast/standard/image-to-video` |
| `media.route.presenter` | `fal/creatify-boreal` | `creatify/boreal` |
| `media.route.presenter_fabric` | `fal/veed-fabric` | `veed/fabric-1.0` (USD 0.15 a second at 720p); set to `veed/fabric-2.0` (USD 0.10 a second, 720p only) since 2026-12-24 |
| `media.route.voice_premium` | `elevenlabs/eleven-v4` (direct) | `eleven_v4` |
| `media.route.voice_standard` | `elevenlabs/eleven-v4-turbo` (direct) | `eleven_v4_turbo` |
| `media.route.voice_fal_premium` | `fal/elevenlabs-v4` | `elevenlabs/tts/eleven-v4` (USD 0.08 per 1,000 characters) |
| `media.route.voice_fal_standard` | `fal/elevenlabs-v4-turbo` | `elevenlabs/tts/eleven-v4-turbo` (USD 0.04 per 1,000 characters) |
| `media.route.voice_fal_seed` | `fal/seed-audio-1.5` (last voice fallback) | `bytedance/seed-audio-1.5/text-to-audio` (USD 0.15 a minute of audio) |
| `media.route.sfx_fal_seed` | `fal/seed-audio-1.5-sfx` (sound cue fallback) | `bytedance/seed-audio-1.5/text-to-audio` (USD 0.0025 a second) |
| `media.route.foley` | `fal/mirelo-foley` (a clip scene's foley) | `mirelo-ai/sfx2.1/video-to-audio/mono` (USD 0.015 a second) |
| `media.route.foley_sonilo` | `fal/sonilo-foley` (foley fallback) | `sonilo/v1.1/video-to-sound-effects` (USD 0.009 a second) |
| `media.route.voice_timings_via_scribe` | timings of a fal voice-over | `false` |

The MF_MEDIA_ENDPOINT_* variables still set the poster endpoints; a platform setting wins over them. The ElevenLabs card's older `voice_model` and `voice_premium_model` stay as the fallback for the two direct voice keys.

A configured model changes the endpoint only. Each route keeps its own request shape, price and timeout, so a new model must take the same input as the one it replaces. Two routes also take the configured model's price: a clip tier set to another known clip model runs as that model (`configuredClipRoutes`), and the Fabric presenter is priced by its Fabric version (`fabricPrices`; a version not listed keeps USD 0.15). That is why the console asks for a short test render before a switch.

## Checks, and why nothing stalls

- The settings are read through the resolver with a one minute cache in memory (and the resolver's five minute Redis cache), so a save takes effect within about five minutes. A failed read keeps the last good settings.
- Every read checks each value: a fal id must look like an endpoint id, and once fal's model list is loaded it must be listed in a category that fits the tier (posters text-to-image or image-to-image, clips image-to-video, presenters image-to-video or audio-to-video, fal voices text-to-speech). An ElevenLabs id must look like `eleven_...`.
- A value that fails runs the route's default, and I log it as an error once an hour per key and value.
- fal's list (about 1,400 endpoints) is read in the background with the platform's fal key and kept for six hours. A lookup never waits for it. Until the first read works, a well formed id is trusted. A failed read backs off from 5 minutes to an hour with jitter.
- A poster setting names one of a text-to-image and edit pair, and the other is derived. When fal's list lacks the derived sibling, that variant keeps the route's own endpoint.
- A queue job (fal, Higgsfield) sends its submit up to 3 times with jittered backoff from 400 ms to 3 s, with one idempotency key for all of them. fal is sent again only after a 429 or 503, because an ambiguous 500 may already have started a paid job. Up to 5 failed status polls in a row are tolerated. A job whose caller set no deadline gives up after 30 minutes, and a job that gives up is cancelled at the provider so it stops costing.

`creatify/boreal` is not in fal's public model list (checked 2026-11-28), so the picker shows it as "not in the list". It still works as the default.

## Voice: ElevenLabs direct first

ElevenLabs direct is always tried first. Only it reads library and cloned voices and returns exact word timings. fal's ElevenLabs routes are fallbacks, matched by tier: `fal/elevenlabs-v4` for premium, and `fal/elevenlabs-v4-turbo` for standard and as the last premium fallback. They run when ElevenLabs is down, out of credit, on the free plan, without a valid key or with its breaker open. fal reads premade voices only, so a library voice is replaced by the nearest premade one and the result records `substituted_for`.

On fal I ask for timestamps. When fal returns usable timings the captions use them. When it does not and `media.route.voice_timings_via_scribe` is on, `fal-ai/elevenlabs/speech-to-text/scribe-v2` (USD 0.008 per started minute, so a short line pays a whole minute) times the audio within 30 seconds and its cost is added to the voice-over. Otherwise, or when Scribe fails, the timings are estimated and the assembler's re-alignment places them on the speech. The result says where the timings came from (`timings`: provider, scribe or estimated).

### Seed Audio 1.5, the last fallback (2026-12-05)

ByteDance's Seed Audio 1.5 on fal (`fal/seed-audio-1.5`) runs after every ElevenLabs route, on every tier. It is a fallback route priced at USD 0.17 per 1,000 characters (fal bills USD 0.15 a minute of audio, and my trial read about 15 characters a second), so it scores below both fal ElevenLabs routes and runs only when they have failed, are out of fal balance or have their breaker open. It needs the fal key and fal balance like the other fal routes, has a 90 second cap per attempt and shares the router's breaker.

It has no voice ids. The route describes the speaker in the prompt: the chosen voice's gender, a Kenyan accent (British, American or Nigerian when the chosen voice has that accent and the script is in English), the language (English or Swahili), the delivery's direction as the tone, and the script in quotes without direction tags. The result names the voice "Seed Audio female" or "Seed Audio male" and records `substituted_for`. It returns no word timings, so the captions use Scribe when `media.route.voice_timings_via_scribe` is on and estimated timings otherwise.

A business name that does not read plainly can carry a pronunciation hint: the tenant's `brand_say` (profile, "How to say your business name", for example "Code-ver-tex"). marketflow-api sends it on the render as `brand_say`, and when the lines name the business, the Seed Audio prompt adds "saying the name ... as ...". The ElevenLabs routes are left as they are, since their voices read most names well and a respelled script would change the captions. The owner chose this on 24 December 2026.

For sound cues, `fal/seed-audio-1.5-sfx` follows fal's ElevenLabs sound effects. Seed Audio has no length field, so the prompt asks for the length and for no speech or music. Music stays on ElevenLabs.

The comparison and the trial are in the marketflow docs, sprint 28, "Seed Audio 1.5 against ElevenLabs".

### Foley for clip scenes (2026-12-24)

A video to audio model watches each made clip and adds the sounds of what is on screen: steps, a door, a till, a street. The owner chose the routes and the scope on 24 December 2026.

- Mirelo SFX 2.1 mono (`fal/mirelo-foley`) goes first and Sonilo v1.1 (`fal/sonilo-foley`) follows it. Both run on fal with the fal key and balance, cap at one clip's length and share the router's breaker.
- Mirelo is sent one sample (fal bills each one), the scene's length, `preserve_speech` false and a negative prompt that keeps out music, singing and speech, because the ad's own voice and music are mixed in later. Sonilo is sent `keep_speech_vocal` false. Both return an MP3.
- Foley runs on every made clip scene of an ad from the sound cue level up: every paid ad, since credit tenants get cues. A presenter scene (a talking face), a still and the owner's own footage get none.
- It is mixed at `MF_AUDIO_FOLEY_GAIN` (default 0.3) under the voice and music, cut to its scene with a short fade so it never runs into the next scene. A gain of 0 switches foley off for the platform.
- It is quoted with the cues and music and charged after the render for what was made, under the render's `:audio` charge key. A balance short of it lowers the sound level like cues do.
- The owner can switch it off per video in the Sound panel (`foley: "off"` on the render and quote). The quote names its part as `foley_credits`.
- Foley belongs to its clip. It is kept with the clip in the scene cache and reused with it, so a revision that keeps a clip pays nothing for its foley, and a remade clip gets new foley. A clip the review remakes drops the old foley from the mix.
- A scene whose foley fails on both routes keeps its own cue and the transition sounds; the render never waits more than three minutes for foley, and three scenes are made at a time.

The Sound panel on the script review plays the shared whoosh, end card chime and opening sting from the platform library: `GET /api/v1/os/creative/voices` returns their links as `sound_samples`. A sound the library has not made yet is left out, and nothing is made for a preview.

Code: `internal/media/foley.go`, `SoundSamples` in `internal/media/transitions.go`.

### Presenter voice trimmed before lip-sync (2026-12-24)

A talking face is billed per started second, so the silence at the start and end of a presenter scene's voice-over is cut before the lip-sync run. The cut keeps a pad of `MF_AUDIO_PRESENTER_PAD_SECONDS` (default 0.15 s, at most 1 s; "off" keeps the voice whole) around the speech the assembler finds, and the word timings move with it. Less than 0.1 s to cut is left alone. A cut that fails keeps the whole voice-over and logs it. Only presenter scenes are trimmed; the owner chose this on 24 December 2026.

Code: `internal/media/presenter_trim.go`.

The owner first asked for a setting to prefer fal for premade voices. On 28 November 2026 the owner decided against it: ElevenLabs direct is always preferred, so that setting does not exist.

## Sizes, logos and shared items

- Higgsfield Soul v2 has no 4:5 shape. A 4:5 still asks for 3:4, the nearest one it lists, and is then fitted to 4:5. It used to ask for 9:16 and lost almost a third of its height.
- A poster costs the same in every size. `GET /api/v1/os/creative/quote` takes `tier`, `count`, `format` and `text_card`, prices the tier the poster is really made at (premium by default for the platform account), refuses a size the poster route refuses, and quotes a text card at 0.
- An SVG logo is drawn to a PNG with `rsvg-convert`, which the Docker image installs because Alpine's ffmpeg has no SVG decoder. This covers videos, posters and end cards (`internal/media/svg_logo.go`).
- A platform library item that two renders need at the same time is made once. The second waits up to 45 seconds for a sound or 4 minutes for a clip, then makes its own (`internal/media/library_fill.go`).

### December model update (2026-12-16)

I replaced a model where the new one is better and costs no more, and added the rest as fallbacks.

| Use | Before | Now | Price |
|---|---|---|---|
| Poster or still drawn from words | Seedream v5 lite, USD 0.035 | Seedream v5.5 | USD 0.03 up to 2,601,123 pixels, so I ask for 1440x1800, 1206x2144, 2144x1206 or 1600x1600 |
| Poster or still with photos | Seedream v5 lite, USD 0.035 | unchanged | v5.5 costs USD 0.03 plus USD 0.012 a photo |
| Standard clip, first fallback | Hailuo 2.3 on Higgsfield | MiniMax H3 Max Turbo (`fal/minimax-h3-max-turbo`) | USD 0.04/s at 768p |
| Premium clip, after the paid-test routes | Kling 3.0 | MiniMax H3 (`fal/minimax-h3`) | USD 0.06/s at 768p |

- Kling 3.0 Pro still goes first for scenes that show screens or signs, because it takes a negative prompt and H3 does not.
- H3 makes 5 to 15 s and its default resolution is 2K, which costs more, so the route always asks for 768P.
- The route key `fal/seedream-v5-lite` keeps its old name, because saved policies and cost records use it. Its price stays at USD 0.035, the dearer of the two models behind it.
- H3 Max Turbo won the paid side by side against Hailuo 2.3 Fast (see the next section). Seedance 2.5 Flash costs USD 1.51 for 5 seconds, above the limit of one comparison, so it was not in it.

Text models follow the provider settings. The client now sends OpenAI's newer models (`gpt-5` on and the o-series) `max_completion_tokens` and no temperature, and turns reasoning off when the call carries tools, which is the only way `gpt-6-luna` takes tools on Chat Completions. `gpt-6.2-sol` takes no tools there at all, so it must not be named for a class that calls tools.

The text providers have no call that reads a prepaid balance, so the balance watcher cannot warn before they run out. When one refuses a call because its account has no credits, the model router reports it, the platform owner gets the same "balance empty" alert as for fal and ElevenLabs (once a day, with the provider's billing page), and that model rests for 10 minutes while the next target answers (`ai.NoCredits`, `Router.SetNoCredits`, `providerbalance.Watcher.Refused`).

### Comparing clip models before a switch (2026-12-16)

A platform owner can make the same 5 second clip on up to four clip models (one through the route alone, two or more on the screen) under Platform > Providers > fal.ai and then switch a tier to the better one. Service key routes:

| Route | What it does |
|---|---|
| `GET /api/v1/internal/creative/clip-trials` | The models a comparison can run with their cost, the cost limit, and the last comparisons (20 kept, for 90 days, in Redis). |
| `POST /api/v1/internal/creative/clip-trials` | Starts a comparison and answers 202. Each model runs once on its own, with no fallback, so every clip is the work of the model named beside it. |
| `GET /api/v1/internal/models/prices?provider=&models=` | The list price per million tokens this service costs each text model at. |

- `MF_MEDIA_TRIAL_MAX_USD` caps one comparison (default 1). A dearer choice is refused before anything is paid.
- The cost goes to the cost ledger of the organisation the caller signed in with.
- A tier saved with H3 or H3 Max Turbo sends that model's own input (768P, its own lengths) and is costed at its own price.

First comparison, 16 December 2026: a data centre aisle without people, a slow push in, 5 seconds, USD 0.69 in all.

| Model | Cost | Time | Result |
|---|---|---|---|
| Hailuo 2.3 Fast | USD 0.19 | 56 s | Added three people and a bottle with garbled text |
| MiniMax H3 Max Turbo | USD 0.20 | 11 s | True to the photo |
| MiniMax H3 | USD 0.30 | 96 s | True to the photo |

Second comparison, the same day: a busy shop counter, five people, cash changing hands, 5 seconds, USD 0.39 in all.

| Model | Cost | Time | Result |
|---|---|---|---|
| Hailuo 2.3 Fast | USD 0.19 | 81 s | The customer vanishes, the owner turns away, the money loses its shape, the camera drifts off the till |
| MiniMax H3 Max Turbo | USD 0.20 | 9 s | Faces, uniforms, till and cash stay the same. Small flaws: a person at the back gains a bottle, the till screen lights up |

- The standard clip tier (`media.route.video_standard`) runs MiniMax H3 Max Turbo in production since that day. The built-in default stays Hailuo 2.3 Fast.
- Our standing prompt lines spoke of people and "the product" in every clip, and Hailuo drew both into a scene that had neither. A clip prompt now speaks of people only when the scene names them, and of a product only when one is shown (`clipPrompt` in `internal/media/clip.go`). Every other scene is told that nobody new comes into view.

Code: `internal/media/clip_trials.go`, `internal/llm/price_lookup.go`, `internal/httpapi/handlers/clip_trials.go`, `internal/httpapi/handlers/model_prices.go`.

### Seedance 2.5 on fal, and Boreal gone (2026-12-11)

The new-models notice listed fal's `bytedance/seedance-2.5/reference-to-video` and `bytedance/seedance-2.5/image-to-video`, and ElevenLabs' `eleven_voice_changer_v2`. What I found and did:

- fal prices Seedance 2.5 at USD 0.0214 per 1,000 tokens, about USD 0.46/s at 720p, the same as we pay Higgsfield for the premium presenter. It is no cheaper, so it became a backup: `fal/seedance-2.5-720p` runs after Higgsfield's Seedance 2.5 and before Aurora on the premium presenter, with the same input except that fal takes the duration as a string, and the same 4 s minimum.
- Seedance 2.5 Flash costs USD 0.014 per 1,000 tokens, about USD 0.30/s at 720p, the same as Seedance 2.0, our premium motion route. I ran both on the same 4 s, 480p scene, a photo of our network rack, with the same prompt (about USD 0.55 each). Flash pushed in smoothly and kept the rack and cables true to the photo; 2.0 redrew the patch panels by the third second. So `fal/seedance-2.5-flash` is now the premium motion poster default, with Higgsfield's Seedance 2.0 behind it at the same price per second.
- Seedance 2.5 on fal refuses an image that may show a real person ("likenesses of real people", partner validation). A photo of our students was refused before any charge. A consented brand-face presenter would be refused the same way, so that case falls through to the next route.
- `creatify/boreal` is gone from fal: it is missing from fal's model search and price list, and a request answers 404 "Application boreal not found" while Fabric answers a free validation error. The code default moved to VEED Fabric on 2026-12-05, so nothing changed in production.
- Nothing in MarketFlow changes a recorded voice, so `eleven_voice_changer_v2` has no job to replace.

## Upgrades

When the owner presses Sync models on the fal.ai or ElevenLabs card, marketflow-api moves a tier to a newer version of the same family and variant (for example `eleven_v4` to `eleven_v5`, or `elevenlabs/tts/eleven-v4-turbo` to `eleven-v5-turbo`), keeps the replaced id for revert and tells the platform admins on Slack and by email. A different family, another variant or a preview build stays a recommendation. The rules are in marketflow-api `internal/platform/modelcatalog/autopick.go`.
