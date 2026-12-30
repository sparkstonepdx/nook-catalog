# Reports

Error reports from every app on a [nook](https://github.com/sparkstonepdx/nook) server: one install serves them all. When something breaks in an app, whoever is using it can send what happened, and you read it here.

- **Repeats are one problem:** reports from an app with the same message are grouped (numbers in it don't count), with how many there are and which versions they came from.
- **You hear about news, not repeats:** an email or a push the first time a problem shows up. Mark it done, and it opens again, with another notice, only if it comes back in a version it hadn't been reported from.
- **Private:** reading reports takes your nook login. Sending them is open, so people using your apps need no account.

## Setting it up

1. Install Reports from the store.
2. For a push, bind it to ntfy's notify service and subscribe to the `reports` topic, signed in with your ntfy login. For an email, bind Mail relay and set `NOTIFY_EMAIL` and `NOTIFY_FROM`.
3. In each app's build, fetch its config:

```yaml
- name: Reports config
  run: |
    curl -fsS -H "Authorization: Bearer $NOOK_TOKEN" https://reports.example.com/v1/config > public/reports.json
  env:
    NOOK_TOKEN: ${{ secrets.NOOK_TOKEN }}
```

`reports.json` is `{"app", "send"}`. An app can send reports once its build has asked for this.

## In the app

```js
const { send } = await (await fetch("/reports.json")).json();
await fetch(send, {
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify({
    message: "TypeError: x is undefined", // the only one it needs; reports are grouped by it
    stack: error.stack,
    build: "688c1f967694",                // your app's version
    text: "I tapped Combine",             // what the person says they were doing
    details: { browser: navigator.userAgent, online: "true" },
    log: "…",                             // what the app did before it
  }),
});
```

Two things for the app to get right:

- **Show the error outside your framework.** An error can stop the framework drawing, and a popup made with it never appears. Use plain DOM.
- **Take out what's private before sending:** links that give access, names, tokens. Reports keeps what it's given.

## Reading them from a script

`GET /v1/problems` with an app's `NOOK_TOKEN` returns that app's open problems with their reports, as JSON.

## Limits

| | |
|---|---|
| A report | 128 KB. The message is cut at 500 bytes, the stack at 4,000, the words at 2,000, and the log to its last 48 KB |
| Sending | 30 an hour from one address, 600 an hour for one app |
| Notices | 10 an hour for one app |
| Kept | The last 20 reports of a problem and 200 problems an app; past that, done ones go first, then the one longest without a report |

The address a report came from isn't kept.

## Where it keeps things

`data/reports/APP/PROBLEM.json`, one file a problem. In your backups, readable with anything.
