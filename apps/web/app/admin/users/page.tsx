import type { Metadata } from "next";
import { UsersPage } from "@/components/admin/users";
import { admin } from "@/content/admin";

export const metadata: Metadata = { title: admin.userMgmt.pageTitle };

export default function AdminUsersPage() {
  return <UsersPage />;
}
