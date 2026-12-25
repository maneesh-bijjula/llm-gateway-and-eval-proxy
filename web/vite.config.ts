import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    port: 5173,
    proxy: {
      '/v1': 'http://localhost:8088',
      '/api': 'http://localhost:8088',
      '/metrics': 'http://localhost:8088',
      '/healthz': 'http://localhost:8088',
    },
  },
});
