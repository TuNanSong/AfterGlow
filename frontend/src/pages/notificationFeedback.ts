import { isUncertainNetworkError } from "../lib/api";
import { errorMessage, formatDate } from "../lib/utils";
import type { NotificationChannel, NotificationDelivery, NotifyChannelKind, NotifyStageFilter } from "../types";

interface ChannelInput {
  label: string;
  kind: NotifyChannelKind;
  stageFilter: NotifyStageFilter;
  endpoint: string;
  secret: string;
  extraKey?: string;
  extraValue: string;
}

// Metadata edits must never post a masked address, empty credentials or a
// stale enabled flag. Replacing the destination always uses newly typed data.
export function channelMutation(
  input: ChannelInput,
  editing: NotificationChannel | null,
  replaceDestination: boolean,
) {
  const metadata = { label: input.label.trim(), stage_filter: input.stageFilter };
  if (editing && !replaceDestination) return metadata;
  const route = {
    endpoint_url: input.endpoint.trim(),
    secret_token: input.secret.trim(),
    extra_config: input.extraKey && input.extraValue.trim()
      ? { [input.extraKey]: input.extraValue.trim() }
      : {},
  };
  return editing ? { ...metadata, ...route } : { ...metadata, ...route, kind: input.kind, enabled: true };
}

const cancellationReasons: Record<string, string> = {
  "owner confirmed safe before dispatch": "本人已报平安",
  "channel disabled before dispatch": "发送前通道已暂停",
  "channel no longer subscribes to this stage": "当前提醒时机不再包含此阶段",
  "superseded by newer state epoch": "提醒所属阶段已经结束",
};

export function deliveryFeedback(item: Pick<NotificationDelivery,
  "status" | "attempt_count" | "next_retry_utc" | "last_error" | "last_http_status"
>) {
  if (item.status === "CANCELLED") {
    return cancellationReasons[item.last_error] || item.last_error || "此提醒已取消";
  }
  const notes: string[] = [];
  if (item.attempt_count > 0) notes.push(`已尝试 ${item.attempt_count} 次`);
  if (item.status === "FAILED_RETRYING" || item.status === "DEAD_LETTER") {
    if (item.last_error) notes.push(item.last_error);
    else if (item.last_http_status > 0) notes.push(`HTTP ${item.last_http_status}`);
    if (item.status === "DEAD_LETTER") {
      notes.push("已停止重试，请核对配置。测试不会补发这条提醒。");
    } else if (Number.isFinite(Date.parse(item.next_retry_utc))) {
      notes.push(`计划于 ${formatDate(item.next_retry_utc)} 重试`);
    } else {
      notes.push("重试时间待更新");
    }
  }
  return notes.join(" · ");
}

export function channelTestProblem(reason: unknown) {
  if (isUncertainNetworkError(reason)) {
    return "测试结果暂未确认，请先检查接收端并刷新通道状态，避免重复发送。";
  }
  return errorMessage(reason);
}

