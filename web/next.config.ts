import type { NextConfig } from "next";
import { devApiRewrites } from "./src/lib/devApiRewrites";

// S-141: bake the release version + commit into the bundle. The Images workflow
// passes SKQUAD_VERSION / SKQUAD_COMMIT as Docker build args; `next.env` inlines
// NEXT_PUBLIC_* values into the client bundle at build time, so the rail and the
// About page show the identity of this exact bundle. A plain `next build` outside
// the release pipeline leaves them empty and the UI shows "unknown".
const nextConfig: NextConfig = {
  env: {
    NEXT_PUBLIC_SKQUAD_VERSION: process.env.SKQUAD_VERSION ?? "",
    NEXT_PUBLIC_SKQUAD_COMMIT: process.env.SKQUAD_COMMIT ?? "",
  },
  // S-492: "/" goes to the dashboard before anything renders. A redirect
  // from app/page.tsx would run inside the root layout's sign-in gate and
  // so only after sign-in, leaving a signed-out visitor on "/".
  async redirects() {
    return [{ source: "/", destination: "/dashboard", permanent: false }];
  },
  // S-394: `next dev` only; see src/lib/devApiRewrites.ts.
  async rewrites() {
    return devApiRewrites(process.env);
  },
};

export default nextConfig;
