# A camera takes a Picture on demand, for a Member

A camera's Picture is the latest still image its Bridge has, read without waking it (ADR 0036): on a camera on battery it may be hours old. A Member, a Program especially (an assistant asked "what does the garden look like?"), may need one taken now, and a Live view is a stream to decode, not an image. A Bridge whose cameras can take a still image on demand implements a third optional interface of the `bridge` contract, `bridge.PictureTaker`, beside `bridge.Cameras`:

- `TakePicture(ctx, address, function)` has the camera take a still image now, waking it if it sleeps, and returns it once taken, as a `bridge.Picture`: its bytes, its content type, and when the camera took it. Oiko gives up when `ctx` ends, 30 seconds at most, and logs the Bridge's errors, which must not hold a URL that grants the image.

`POST /api/picture`, with `{"target": "device:<id>/<function>"}`, answers with the image, its `Content-Type`, and when it was taken as its `Last-Modified`. It is a POST beside `GET /api/picture`, which reads the latest Picture: taking one changes something, it wakes the camera. A Member or an Admin takes one, never a Guest: waking a camera costs its battery and is recorded in the home's past, which a Guest does not read (ADR 0023). Every camera may take one; no camera is set apart.

A camera takes at most one Picture a minute. Within that minute, whoever asks is served the one just taken, with when it was taken, and nothing wakes the camera; one asking while it is taking waits for it. Each Picture a camera takes is recorded in its History, with its Origin and when: like a Live view (ADR 0036), it is something the camera went through, and the household may want to know who looked. A Picture served again is not recorded: the camera did not wake.

## Considered Options

- **`GET /api/picture` waking the camera when its Picture is old**: no new route, but a Tile refreshing every few minutes would then wake every camera on battery, and a Guest could.
- **Adding `TakePicture` to `bridge.Cameras`**: one interface, but a camera that streams permanently (a wired RTSP camera) has no such thing, and every existing type of Bridge with cameras would break.
- **Taking the Picture from a Live view's first key frame**: no new contract, but it decodes H.264, which Oiko never does (ADR 0036), and it opens a stream for one image.
- **A Picture taken as a new kind of Event**, so Automations could follow it: it would put the image's existence in every Update for nothing anyone asked; the History records it as a marker, like a Live view.
- **No limit, or one per caller**: a Program in a loop would drain a camera's battery; one minute per camera, whoever asks, bounds it (ADR 0034).

## Consequences

- **Contract.** `bridge.PictureTaker` joins the contract: a minor release during v0 (ADR 0019). `bridgetest` takes a Picture as Oiko does. The reference is oiko-arlo, through Arlo's full-frame snapshot.
- **History.** `history.db` goes to format 4, adding a table of the Pictures taken: the camera Function, its Device, when, and the Origin. The History of a camera's Device shows each as a marker, beside its Live views.
- **Memory.** Oiko keeps in memory the last Picture each camera took, one per camera, to serve it again within its minute.
- **Answers.** As a Live view: 404 when the Target is no camera or its Bridge takes no Pictures, 503 while the Bridge is offline, 502 when the camera or its Bridge gave no answer, what it said logged, never answered.
