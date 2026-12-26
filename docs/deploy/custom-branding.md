# Custom branding

Show the name, the logos and the color of your organization on the dashboard, the sign-in page and the block page.

## Before you start

- You need an Enterprise license key. If the key has a list of features, the list must include `branding`. Other keys always show the kudurru brand.
- You need the permission `settings.write`.
- On a SQLite cluster, a follower sends the change to its primary. On nodes with `cluster.role: static`, you cannot change the branding in the dashboard.

## Set the branding

1. Open **Settings** > **Branding**.
2. Enter the name of the organization.
3. Upload a light and a dark logo. If you upload only one, kudurru uses it for both modes.
4. If you want, upload a browser icon and enter an accent color.
5. Save the changes.

The dashboard shows the new brand after some seconds. A restart is not necessary.

| Item | Limit |
|---|---|
| Name | 80 characters |
| Logo | PNG, 64 KiB, 1024 × 1024 pixels |
| Browser icon | PNG, 64 KiB, 256 × 256 pixels |
| Accent color | `#RRGGBB` |

kudurru does not accept SVG files, animated PNG files, custom CSS or the URL of an image.
It calculates text colors that you can read from the accent color. The colors of the DNS status do not change.

## Use the API

Send the same values to `PATCH /api/v1/settings`:

```json
{
  "branding": {
    "name": "Example Network",
    "accentColor": "#2457A6"
  }
}
```

`logoLight`, `logoDark` and `favicon` accept a `data:image/png;base64,...` value. An empty value gives the default back.

## When the license ends

After the 30-day grace period, the kudurru brand returns. kudurru keeps your branding for a new key.
DNS answers and the block page continue to work.
