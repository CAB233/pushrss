import { useState } from "react";
import { CheckCircle2, FileCode2, Loader2, Upload } from "lucide-react";
import { toast } from "sonner";
import { mutate } from "swr";
import { Button } from "../ui/button.tsx";
import { Checkbox } from "../ui/checkbox.tsx";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "../ui/dialog.tsx";
import { Input } from "../ui/input.tsx";
import { Label } from "../ui/label.tsx";
import { Textarea } from "../ui/textarea.tsx";
import {
  api,
  boostPolling,
  CHANNEL_META,
  useChannels,
} from "../../lib/client.ts";
import type { OpmlImportResult } from "../../lib/types.ts";

const MAX_OPML_FILE_BYTES = 2 * 1024 * 1024;

interface OpmlDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function OpmlDialog({ open, onOpenChange }: OpmlDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        {open && <OpmlForm onClose={() => onOpenChange(false)} />}
      </DialogContent>
    </Dialog>
  );
}

function OpmlForm({ onClose }: { onClose: () => void }) {
  const { data: channels = [] } = useChannels();
  const [xml, setXml] = useState("");
  const [fileName, setFileName] = useState<string | null>(null);
  const [channelIds, setChannelIds] = useState<string[]>([]);
  const [importing, setImporting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<OpmlImportResult | null>(null);

  async function handleFileChange(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    setError(null);
    setResult(null);
    if (file.size > MAX_OPML_FILE_BYTES) {
      setError("OPML 文件不能超过 2 MB。");
      e.target.value = "";
      return;
    }
    try {
      const content = await file.text();
      setXml(content);
      setFileName(file.name);
    } catch {
      setError("读取文件失败，请重试或直接粘贴 OPML 内容。");
    }
  }

  function toggleChannel(id: string, checked: boolean) {
    setChannelIds((prev) =>
      checked ? [...prev, id] : prev.filter((c) => c !== id)
    );
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!xml.trim()) return;
    setImporting(true);
    setError(null);
    setResult(null);
    try {
      const res = await api<OpmlImportResult>("/api/feeds/opml", {
        method: "POST",
        body: { xml, channelIds },
      });
      setResult(res);
      boostPolling();
      await mutate("/api/feeds");
      if (res.imported > 0) {
        toast.success(`已导入 ${res.imported} 个订阅源`);
      } else if (res.failed.length > 0) {
        toast.error(`导入完成，${res.failed.length} 个订阅源失败`);
      } else {
        toast.info("没有需要新增的订阅源");
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "导入失败");
    } finally {
      setImporting(false);
    }
  }

  return (
    <form onSubmit={handleSubmit} className="flex flex-col gap-5">
      <DialogHeader>
        <DialogTitle>导入 OPML</DialogTitle>
        <DialogDescription>
          上传 .opml 或 .xml 文件，或直接粘贴 OPML
          内容。已存在的订阅地址会自动跳过。
        </DialogDescription>
      </DialogHeader>

      <div className="flex flex-col gap-2">
        <Label htmlFor="opml-file">上传 OPML 文件</Label>
        <Input
          id="opml-file"
          type="file"
          accept=".opml,.xml,text/xml,application/xml"
          onChange={handleFileChange}
          className="cursor-pointer file:mr-3 file:rounded-md file:bg-muted file:px-2.5 file:py-1 file:text-xs file:font-medium file:text-foreground"
        />
        {fileName && (
          <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
            <FileCode2 className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="truncate">已读取文件：{fileName}</span>
          </p>
        )}
      </div>

      <div className="flex flex-col gap-2">
        <Label htmlFor="opml-xml">OPML 内容</Label>
        <Textarea
          id="opml-xml"
          rows={6}
          value={xml}
          onChange={(e) => {
            setXml(e.target.value);
            setResult(null);
          }}
          placeholder="选择文件，或在此粘贴 OPML XML 内容"
          className="bg-background font-mono text-base leading-relaxed md:text-xs"
        />
      </div>

      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1.5 text-sm font-medium">
          默认推送渠道（可选）
        </legend>
        {channels.length === 0
          ? (
            <p className="rounded-lg border border-dashed border-border/80 bg-muted/30 px-3.5 py-3 text-sm text-muted-foreground">
              还没有推送渠道，导入后可在「推送渠道」中再绑定。
            </p>
          )
          : (
            <div className="grid gap-2 sm:grid-cols-2">
              {channels.map((c) => {
                const Icon = CHANNEL_META[c.type].icon;
                return (
                  <Label
                    key={c.id}
                    className="flex cursor-pointer items-center gap-2.5 rounded-lg border border-border/80 bg-background px-3 py-2.5 font-normal transition-colors hover:bg-muted/40 has-[[data-state=checked]]:border-primary/60 has-[[data-state=checked]]:bg-primary/5"
                  >
                    <Checkbox
                      checked={channelIds.includes(c.id)}
                      onCheckedChange={(v) => toggleChannel(c.id, v === true)}
                    />
                    <Icon
                      className="size-4 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                    <span className="truncate">{c.name}</span>
                  </Label>
                );
              })}
            </div>
          )}
      </fieldset>

      {result && (
        <div
          role="status"
          className="flex flex-col gap-2 rounded-lg border border-border/80 bg-muted/40 px-3.5 py-3 text-sm"
        >
          <p className="flex items-center gap-1.5 font-medium tabular-nums">
            <CheckCircle2
              className="size-4 shrink-0 text-emerald-600 dark:text-emerald-500"
              aria-hidden="true"
            />
            导入完成：新增 {result.imported} 个，跳过 {result.skipped} 个，失败
            {" "}
            {result.failed.length} 个
          </p>
          {result.failed.length > 0 && (
            <ul className="max-h-32 space-y-1 overflow-y-auto text-xs text-destructive">
              {result.failed.map((item, idx) => (
                <li key={`${item.url}-${idx}`} className="break-all">
                  <span className="font-mono">{item.url}</span>
                  <span>：{item.reason}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {error && (
        <p
          role="alert"
          className="rounded-lg bg-destructive/10 px-3 py-2 text-sm text-destructive"
        >
          {error}
        </p>
      )}

      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {result ? "关闭" : "取消"}
        </Button>
        <Button type="submit" disabled={importing || !xml.trim()}>
          {importing
            ? <Loader2 className="animate-spin" aria-hidden="true" />
            : <Upload aria-hidden="true" />}
          {importing ? "正在导入…" : "开始导入"}
        </Button>
      </DialogFooter>
    </form>
  );
}
