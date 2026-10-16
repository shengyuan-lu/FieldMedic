# Dashboard

The agent's HTTP API (`web.go`, sign-in in `auth.go`) and the dashboard it serves. The dashboard is TypeScript with no framework, bundled by esbuild into `static/app.js`, which the Go binary embeds and the repo keeps, so building Go needs no Node.

## Map

- `src/incidents.ts`: folds events into incidents and their repair trees; no DOM, so it is the part under test
- `src/incident-view.ts`: draws one incident
- `src/app.ts`: the pages
- `src/api.ts`: requests and sign-in
- `src/labels.ts`: display names for checks, faults, event kinds and statuses
- `src/dom.ts`: small helpers for building elements and formatting values
- `static/`: the page, stylesheet and the generated bundle

## Build and test

- `make web` rebuilds `static/app.js`; `make test` does too, then type-checks and runs `incidents.test.ts`.
- Commit `static/app.js` with every change to `src/`: CI fails if the committed bundle differs from a fresh build. Never edit it by hand.

## Style

- Strict TypeScript that Node can run without compiling: only erasable syntax (no enums, namespaces or parameter properties), and imports name the `.ts` file.
- Build elements with the helpers in `dom.ts`, setting text rather than HTML, since event data comes from the machine and the model.
- Light theme only, for projectors.
- Keep each incident's timeline visible: trim repeated steps, but never fold the timeline away.

## Gotchas

- Event kinds come from `events/` in Go. Adding one there means adding it to `incidents.ts` and a label in `labels.ts`.
- Old events stay in history for 90 days, so keep handling kinds and fields that newer versions no longer write.
