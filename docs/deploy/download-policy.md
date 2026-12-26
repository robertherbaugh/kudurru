# Require HTTPS for downloads

By default, kudurru downloads block lists and the service catalog from `http` and `https` URLs.
Use this setting to refuse all downloads without HTTPS.

## Turn it on

1. Add the setting to `kudurru.yaml` on each node:

   ```yaml
   blocking:
     httpsOnly: true
   ```

   Or set the environment variable `KUDURRU_BLOCKING__HTTPSONLY=true`.
2. Restart the node.

You cannot change this setting in the dashboard or the API.

## Check the result

Open a [list](../guide/dashboard/lists.md) with an `http` URL and click **Refresh now**. The source shows this error:

```text
download policy: HTTPS is required by blocking.httpsOnly
```

Change the URL to `https`. kudurru uses the last good copy of the list until the download is successful.

## What it covers

- It covers block lists, the service catalog and the AdGuard services file.
- It covers each redirect. kudurru stops before it contacts an `http` address.
- The node must trust the certificate of the server. For a private certificate authority, add it to the trust store of the node.
- It does not permit local addresses. For these, also set `blocking.allowLocalListURLs`.
- It does not remove or check copies that the node downloaded before.
- Pasted entries, ConfigMaps and the built-in catalog do not use a download.
