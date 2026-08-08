import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  server: {
    port: 3000,
    proxy: {
      // netbouncer-api (see ../netbouncer-api/deploy/docker-compose.yml)
      "/v1": "http://localhost:8080",
    },
  },
});
