# Studio web UI redesign — brief

**Status:** approved by the user 2026-12-10 ("yes do that"), not started. Write a plan from this brief (superpowers:writing-plans), then execute it.

## Goal

Studio's web UI (`web/`) currently uses plain neutral Tailwind. Make it look and feel like capp-frontend (`../capp-frontend`): the same theme, fonts, components and shell, so the two read as one product.

## Decisions already made

- Copy the pieces into `web/` for now. A shared package may come later; keep the copies easy to lift out.
- Adding the Radix packages and the other capp-frontend UI dependencies is approved: `@radix-ui/react-{dialog,select,label,slot,tooltip,alert-dialog,separator}`, `class-variance-authority`, `clsx`, `tailwind-merge`, `@phosphor-icons/react`, `@fontsource-variable/manrope`, `@fontsource-variable/fraunces`, `@fontsource/ibm-plex-mono` (400/500), and `motion` if the TopBar brush marker needs it.
- Leave out `InkLandscape` (about 1,700 lines of decoration).
- `web/mock-server/backend.ts` stays free of studio concepts: it moves to a shared repo later.

## What to copy from capp-frontend (read-only source)

- `src/styles/theme.css` (Mist & jade tokens as HSL channels, `.dark` deep pine, the `@theme` mapping, `--radius: 3px`) and the font setup in `src/index.css`.
- `src/lib/utils.ts` (`cn`).
- `src/components/ui/`: button (variants including primary/danger, loading spinner), card, badge (success/warning/info/namespace/danger), input (label/error/hint), dialog, alert, label, tooltip, Skeleton, EmptyState, ThemeToggle (and its theme store).
- `src/components/layout/`: Sheet, PageHeader, ResourceList/ResourceRow, StatTile, TopBar (seal, nav with Phosphor icons, cluster/namespace selects, the "More" panel with log out).

## Pages to restyle (all in `web/src/`)

Shell → TopBar; LoginPage; AppLoginPage; HomePage (namespace nav + apps → ResourceList); NewAppDialog → Radix dialog; AppPage (PageHeader, StatTiles, PublishList, PrereqBanner → alert, the new "Open the app" link); SessionPage and its panes (ChatPane, FilesPane, PreviewPane): Sheets in a 3-pane layout, skeleton and empty states. Also show the event stream's "reconnecting" state in the editor (a final-review ruling deferred it here).

## Constraints

- The web tests query by role, label and text (`getByRole("button", { name: "Open editor" })`, "Publish", "Open the app", alert roles, …). Keep every accessible name; run `npm test -w web` after each page.
- Light and dark mode both. Check visually in a browser with `npm run dev:mock -w web` (no backend needed).
- `npm run typecheck`, `npm run build -w web` and the full suite (`make test-go vet fmt-check`, `npm test`, `npm run typecheck`, `scripts/check-helm.sh`) green before committing.
- Commit to `main` (authorised for this repo); end commit messages with the Co-Authored-By line.
