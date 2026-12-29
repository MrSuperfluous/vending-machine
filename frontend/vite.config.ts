import react from "@vitejs/plugin-react";
import { defineConfig, loadEnv } from "vite";

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, ".", "VITE_");
  const proxy = {
    "/api": { target: env.VITE_API_TARGET || "http://127.0.0.1:8080" },
  };

  return {
    plugins: [react()],
    server: { proxy },
    preview: { proxy },
    test: { environment: "jsdom", setupFiles: ["./src/testSetup.ts"] },
  };
});
