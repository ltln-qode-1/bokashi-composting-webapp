import type { Metadata } from "next";
import { DropOffPage } from "@/components/admin/analytics";
import { analytics } from "@/content/analytics";

export const metadata: Metadata = { title: analytics.dropOff.pageTitle };

export default function AdminDropOffPage() {
  return <DropOffPage />;
}
