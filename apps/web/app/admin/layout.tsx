import { notFound } from "next/navigation";
import { AdminShell } from "@/components/admin/AdminShell";
import { getMe } from "@/components/auth/session";

// Outside the (app) layout on purpose: no page_view tracker and no app shell here.
// Non-admins get a 404; the Go API re-checks is_admin from the DB on every /api/admin/* call.
export default async function AdminLayout({ children }: { children: React.ReactNode }) {
  const me = await getMe();
  if (!me?.isAdmin) notFound();
  return <AdminShell>{children}</AdminShell>;
}
