/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { Link } from "@tanstack/react-router";
import { AlertTriangle, ArrowRight, Check, RadioTower } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { IconBadge } from "@/components/ui/icon-badge";
import { useNotifications } from "@/hooks/use-notifications";
import { ANNOUNCEMENT_LEVEL_BADGES } from "@/lib/colors";
import { formatShortDateTime } from "@/lib/time";
import { cn } from "@/lib/utils";

import { getPreviewText } from "../../lib";
import type { AnnouncementPhase } from "../../types";
import { AnnouncementTimeline } from "./announcement-timeline";

/**
 * 控制台首页的公告大屏。
 *
 * 与顶栏横幅的分工是刻意的：横幅回答「有一件事要你处理」，密度高、占 56px，
 * 在除首页之外的每一页都合适；首页这块地方更宽，能把「正在发生什么」讲清楚 ——
 * 标题、两行正文、阶段时间线，一次说完，不用点开。
 *
 * 只认 error / ongoing 两个级别。warning 及以下进右栏面板就够：首屏是拿来
 * 干活的，一条「新增了某个功能」不值得占那块地方。
 *
 * 同一屏只出现一次：AnnouncementBanner 在 /dashboard 下会让位给这块卡。
 */
export function FeaturedAnnouncement() {
  const { t } = useTranslation();
  const { featuredAnnouncement, markAnnouncementAsRead } = useNotifications();

  if (!featuredAnnouncement) return null;

  // hook 的返回类型是 Record<string, unknown>（它同时承载上游 notice），
  // 这里逐字段收窄，不做整体断言 —— 断言会把「字段名写错」变成运行时 undefined。
  const item = featuredAnnouncement;
  const type = typeof item.type === "string" ? item.type : "default";
  const isCritical = type === "error";
  const content = typeof item.content === "string" ? item.content : "";
  const rawTitle = typeof item.title === "string" ? item.title.trim() : "";
  const title = rawTitle || getPreviewText(content) || t("Announcement");
  const phases: AnnouncementPhase[] = Array.isArray(item.phases)
    ? item.phases
    : [];
  const level = ANNOUNCEMENT_LEVEL_BADGES[type];

  return (
    <section
      className={cn(
        "bg-card relative overflow-hidden rounded-2xl border shadow-xs",
        isCritical ? "border-destructive/25" : "border-info/25",
      )}
      aria-labelledby="featured-announcement-title"
    >
      {/* 左侧级别条是辅助：级别文字仍然在，颜色不单独承载语义 */}
      <span
        className={cn(
          "absolute inset-y-0 left-0 w-1",
          isCritical ? "bg-destructive" : "bg-info",
        )}
        aria-hidden="true"
      />
      <div className="flex flex-col gap-4 p-4 pl-5 sm:p-5 sm:pl-6 lg:flex-row lg:items-start">
        <IconBadge tone={isCritical ? "destructive" : "info"} size="lg">
          {isCritical ? <AlertTriangle /> : <RadioTower />}
        </IconBadge>

        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant={isCritical ? "destructive" : "default"}>
              {t(level?.label ?? "Default")}
            </Badge>
            {typeof item.publishDate === "string" && item.publishDate && (
              <span className="text-muted-foreground text-xs tabular-nums">
                {formatShortDateTime(new Date(item.publishDate))}
              </span>
            )}
          </div>

          <h2
            id="featured-announcement-title"
            className="mt-2 text-base font-semibold tracking-tight sm:text-lg"
          >
            {title}
          </h2>
          {content && (
            <p className="text-muted-foreground mt-1 line-clamp-2 text-sm leading-relaxed whitespace-pre-line">
              {content}
            </p>
          )}

          {phases.length > 0 && (
            <div className="mt-3 border-t pt-3">
              <AnnouncementTimeline phases={phases} />
            </div>
          )}
        </div>

        <div className="flex shrink-0 flex-wrap items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            render={<Link to="/announcements" />}
          >
            {t("View details")}
            <ArrowRight data-icon="inline-end" />
          </Button>
          <Button
            size="sm"
            onClick={() => markAnnouncementAsRead(featuredAnnouncement)}
          >
            <Check data-icon="inline-start" />
            {t("I have read")}
          </Button>
        </div>
      </div>
    </section>
  );
}
