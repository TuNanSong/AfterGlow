import { useCallback } from "react";
import { useBeforeUnload, useBlocker } from "react-router-dom";
import { currentDraft, leavesEditor } from "../lib/navigationGuard";
import { Button, Modal } from "./ui";

const descriptions = {
  settings: "离开后，本次设置不会保存。",
  vault: "离开后，信匣里尚未保存的修改会丢失。",
  post: "这篇文章还没有保存，离开后会丢失本次修改。",
  contact: "称呼和联系方式还没有保存。",
  target: "同步目标还没有保存，离开后需要重新填写。",
  reminder: "提醒还没有保存，离开后需要重新填写。",
  witnessCode: "核实码只显示一次。请先下载或抄写，确认保存后再离开。",
  saving: "正在处理这次操作，请等结果返回后再离开。",
};

export function LeaveGuard() {
  const blocker = useBlocker(({ currentLocation, nextLocation }) =>
    leavesEditor(currentLocation, nextLocation) && Boolean(currentDraft()),
  );
  useBeforeUnload(useCallback((event: BeforeUnloadEvent) => {
    if (!currentDraft()) return;
    event.preventDefault();
    event.returnValue = "";
  }, []));

  if (blocker.state !== "blocked") return null;
  const draft = currentDraft();
  const stay = draft === "witnessCode" || draft === "saving";
  return (
    <Modal
      open
      onClose={blocker.reset}
      title={draft === "witnessCode" ? "先保管好核实码" : draft === "saving" ? "请稍候" : draft ? "放弃未保存的修改？" : "离开此页？"}
      description={draft && descriptions[draft]}
    >
      <div className="flex flex-wrap justify-end gap-3">
        <Button data-modal-start variant={stay ? "primary" : "secondary"} onClick={blocker.reset}>
          {stay || !draft ? "返回" : "继续编辑"}
        </Button>
        {!stay && <Button variant={draft ? "danger" : "primary"} onClick={blocker.proceed}>{draft ? "放弃并离开" : "离开"}</Button>}
      </div>
    </Modal>
  );
}
