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
video are never stored; chat turns live in memory only. The only value kept in
`localStorage` is the UI language.

End-to-end tests run against a mock, not against `hearthd`.
`mock/fixture.webm` is a synthetic 8-second colour-card video.
