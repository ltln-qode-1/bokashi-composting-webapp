import type { Metadata } from "next";
import { SegmentCountsPage } from "@/components/admin/analytics";
import { analytics } from "@/content/analytics";

export const metadata: Metadata = { title: analytics.segments.pageTitle };

export default function AdminSegmentsPage() {
  return <SegmentCountsPage />;
}
