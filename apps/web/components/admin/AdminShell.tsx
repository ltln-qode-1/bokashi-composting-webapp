"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import type { ReactNode } from "react";
import { LogoMark } from "@/components/shell/icons";
import { admin } from "@/content/admin";
import { site } from "@/content/site";
import { cn } from "@/lib/cn";

/** Header and sub-page nav shared by every /admin page. */
export function AdminShell({ children }: { children: ReactNode }) {
  const pathname = usePathname();
  return (
    <div className="min-h-dvh bg-bk-admin-bg">
      <header className="border-b border-bk-divider bg-bk-surface">
        <div className="mx-auto flex max-w-[1240px] flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2.5 md:px-6">
          <LogoMark className="size-8 flex-none" />
          <span className="text-base font-bold">{site.name}</span>
          <span className="rounded-full bg-bk-pill-neutral px-2.5 py-1 text-xs font-semibold text-bk-illo-label">
            {admin.brandSuffix}
          </span>
          <nav aria-label={admin.navLabel} className="flex flex-wrap gap-1 md:ml-4">
            {admin.nav.map((item) => {
              const active = item.href === "/admin" ? pathname === "/admin" : pathname.startsWith(item.href);
              return (
                <Link
                  key={item.href}
                  href={item.href}
                  aria-current={active ? "page" : undefined}
                  className={cn(
                    "flex min-h-touch items-center rounded-bk-sm px-3.5 text-sm font-semibold focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-bk-primary",
                    active ? "bg-bk-nav-active text-bk-primary-dark" : "text-bk-ink hover:bg-bk-ground",
                  )}
                >
                  {item.label}
                </Link>
              );
            })}
          </nav>
        </div>
      </header>
      <main className="mx-auto max-w-[1240px] px-4 pb-12 pt-6 md:px-6">{children}</main>
    </div>
  );
}
