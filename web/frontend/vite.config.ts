import { defineConfig, type Plugin } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import { writeFileSync } from 'node:fs';
import { resolve } from 'node:path';

function keepDistPlaceholder(): Plugin {
  return {
    name: 'kintai-keep-dist-placeholder',
    apply: 'build',
    closeBundle() {
      writeFileSync(resolve(import.meta.dirname, 'dist/.gitkeep'), '');
    }
  };
}

export default defineConfig(({ mode }) => ({
  plugins: [svelte(), keepDistPlaceholder()],
  resolve: mode === 'test' ? { conditions: ['browser'] } : undefined,
  server: {
    port: 5173,
    proxy: {
      '/api': { target: 'http://127.0.0.1:8443', changeOrigin: true, secure: false },
      '/auth': { target: 'http://127.0.0.1:8443', changeOrigin: true, secure: false },
      '/healthz': { target: 'http://127.0.0.1:8443', changeOrigin: true, secure: false }
    }
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true
  },
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.ts']
  }
}));
