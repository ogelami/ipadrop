# ipadrop

Tiny self-hosted distributor for iOS ad hoc builds. Upload an `.ipa`, testers open the page in Safari and get the install prompt.

## Run

```sh
UPLOAD_TOKEN=secret docker compose up -d --build
```

It must be served over **HTTPS** (e.g. behind a reverse proxy); iOS refuses to install otherwise.

## Upload

```sh
curl -H "Authorization: Bearer $UPLOAD_TOKEN" -F ipa=@App.ipa -F notes="what changed" https://apps.example.com/upload
```

Or use the form at `/upload`.

## Config

| Env | Default | |
|---|---|---|
| `UPLOAD_TOKEN` | — | required |
| `BASE_URL` | from request / `X-Forwarded-*` | public `https://` URL |
| `SITE_TITLE` | `Ad Hoc Builds` | |
| `PORT` | `8080` | |
| `DATA_DIR` | `/data` | |

The `.ipa` must be signed with an ad hoc profile that includes the tester's device UDID.
