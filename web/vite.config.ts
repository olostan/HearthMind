import { createHash } from 'node:crypto';
import { readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import react from '@vitejs/plugin-react';
import { defineConfig, type Plugin } from 'vite';

/** Fills the service worker's precache list with exactly the built shell files. */
function shellManifest(): Plugin {
  return {
    name: 'shell-manifest',
    apply: 'build',
    closeBundle() {
      const files = (readdirSync('dist', { recursive: true, withFileTypes: true }))
        .filter((f) => f.isFile() && f.name !== 'sw.js')
        .map((f) => '/' + join(f.parentPath, f.name).split('dist/').pop())
        .sort();
      const hash = createHash('sha256');
      for (const f of files) hash.update(readFileSync('dist' + f));
      const sw = readFileSync('dist/sw.js', 'utf8')
        .replace('__SHELL__', JSON.stringify(files))
        .replace('__BUILD__', hash.digest('hex').slice(0, 12));
      writeFileSync('dist/sw.js', sw);
    },
  };
}

export default defineConfig({
  plugins: [react(), shellManifest()],
  server: { proxy: { '/api': 'http://127.0.0.1:8787' } },
  test: { include: ['tests/**/*.test.{ts,tsx}'] },
} as never);
