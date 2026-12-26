# HearthMind web app

React PWA for the `/api/v1` contract in [`../schemas/CONTRACT.md`](../schemas/CONTRACT.md).

```sh
npm ci
npm run build      # type check + production build to dist/ (served by hearthd)
npm test           # unit tests
npm run e2e -- --trace off   # builds, starts mock/server.mjs, runs desktop and phone
npm run mock       # serve dist/ with synthetic data on 127.0.0.1:8787 (admin/pw, adult/pw)
npm run dev        # Vite dev server, proxying /api to the mock or a local hearthd
```

The server must serve `index.html` for unknown non-API paths and `/sw.js` without
long-lived caching. The app works under a strict CSP (`default-src 'self'`).

The service worker caches the built shell only. API responses, thumbnails and
video are never stored; chat turns live in memory only. The only value kept on
the device is the UI language (`localStorage`, and the `hm-prefs` cache so the
service worker can word notifications).

Web Push messages carry no payload: the worker shows one fixed, localized
notification. Push works only in the production build (the worker is not
registered by the development server).

`e2e/a11y.spec.ts` checks accessible names, headings, landmarks and text and
control contrast on every screen in light and dark. It is a smoke check, not a
substitute for testing with a screen reader.

End-to-end tests run against a mock, not against `hearthd`.
`mock/fixture.webm` is a synthetic 8-second colour-card video.
