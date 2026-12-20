import { redirect } from "next/navigation";

// next.config.ts redirects "/" to the dashboard before this renders. This
// page only backs that up.
export default function Home() {
  redirect("/dashboard");
}
