import type { Metadata } from "next";
import { AdminDashboard } from "@/components/admin";
import { admin } from "@/content/admin";

export const metadata: Metadata = { title: admin.pageTitle };

// The admin check lives in app/admin/layout.tsx.
export default function AdminPage() {
  return <AdminDashboard />;
}
