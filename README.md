# RCS Studio

Open-source, air-gap friendly app generation for the RCS stack. A user describes an app, a coding model writes it, and it runs as Capps and cfunc (Fission) functions.

## Layout

| Path | What |
|---|---|
| `cmd/studio/`, `internal/` | The studio API (Go): ports in `internal/ports`, adapters in `internal/adapters/<port>/<name>`, chosen by `driver` in the config (`config/studio.example.yaml`) |
| `schema/` | `rcs-app.schema.json`, the single source of truth for each app's `rcs-app.yaml` |
| `sdk/` | `@dana-team/sdk`: the manifest loader, data API, auth, functions contract and preview helpers used by generated apps |
| `templates/` | App skeletons the model edits (`ts-react-hono`) |
| `workspace/` | The live-preview workspace agent and its image |
| `Dockerfile` | The studio API image: the binary plus the packed template |
| `deploy/helm/studio/` | Helm chart: studio as a Capp, always one replica |
| `docs/deployment.md` | **Deployment guide**: every dependency, mirror list and configuration needed to run studio |
| `docs/specs/` | Design spec |
| `docs/plans/` | Implementation plans, with progress |

Studio is the Go API (apps, editing sessions with a live preview, the coding agent, commits to GitLab, publishing, the login broker for generated apps and background jobs). Its UI is the **Studio** section of the RCS console, in [capp-frontend](https://github.com/dana-team/capp-frontend) (`src/studio/`); see the deployment guide §8.11.

## Deploying

See the [deployment guide](docs/deployment.md): build the images (§4), then `helm upgrade --install studio deploy/helm/studio -f my-values.yaml` (§8.10).

> **Shared credentials (POC):** by default studio copies one registry robot account and one GitLab credential into every namespace that uses it. A team that can create builds or read Secrets in one of those namespaces can push over another team's images or clone another namespace's repositories. Replace the `shared` CredentialProvider to remove this risk; see [§7 of the guide](docs/deployment.md#7-credentials-and-the-shared-credential-risk).

## Development

Requires Node 24 or later and Go 1.27 or later.

```bash
npm install
npm test          # all npm workspaces
npm run typecheck
make test-go vet fmt-check   # the Go service (never `go test ./...`: it would walk node_modules)
scripts/check-helm.sh        # the Helm chart (needs helm 3)
```
