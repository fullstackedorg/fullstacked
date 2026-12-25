# auth

```ts
import auth from "fullstacked/auth";
```

A small helper for popup sign-in flows: it opens a page in a popup and resolves with the message that page posts back.

```ts
authenticate(url: string, opts?: { windowFeatures?: string }): Promise<any>
```

1. `auth=1` is added to `url`'s query, so the sign-in page knows it runs in a FullStacked popup.
2. `url` is opened with `window.open`, centered at 500×600 unless `windowFeatures` is given.
3. The promise resolves with the `data` of the first `message` event the window receives. If that `data` is an `Error`, it rejects instead.

One sign-in runs at a time: calling `authenticate` again rejects the one still waiting with `Authentication cancelled`.

The sign-in page ends the flow with `window.opener.postMessage(result, "*")`. Pick a target origin that fits your flow.

```ts
const session = await auth.authenticate("https://accounts.example.com/sign-in");
```

## In the native apps

Identity providers refuse sign-in inside embedded webviews, so the apps open the page in the system browser instead of a popup: `ASWebAuthenticationSession` on iOS and macOS, Custom Tabs on Android, the default browser on Windows. They add `native=1` and `callback_scheme=fullstacked-auth` to the query. The sign-in page then ends the flow by redirecting to `fullstacked-auth://auth?<result as query parameters>`, and the app delivers those parameters, as an object, as the `message` the promise resolves with. There is no `window.opener` in this mode. Parameters that arrive while no sign-in is waiting are dropped.

On Linux the page opens in a window of the app: the Qt app ends the flow as above, the GTK app with `window.opener.postMessage`.

Closing the page without signing in rejects with `Authentication Canceled` on iOS, macOS, Android and Linux. Windows can't tell that the browser's tab was closed: give your UI a way to cancel.

The module only uses `window`, so it is for pages, not workers or scripts.

## Test a sign-in

A project of one file is enough. In `test-auth/index.ts`:

```ts
import auth from "fullstacked/auth";

const button = document.createElement("button");
button.innerText = "Sign in";
const result = document.createElement("pre");
document.body.append(button, result);

// from a click: browsers block popups that open on their own
button.onclick = async () => {
    const session = await auth.authenticate(
        "https://accounts.example.com/sign-in"
    );
    result.innerText = JSON.stringify(session, null, 4);
};
```

Run it with `fullstacked test-auth`, or `run test-auth` in the app.
