const serviceStatus = document.getElementById("serviceStatus");
const meetingName = document.getElementById("meetingName");
const language = document.getElementById("language");
const detail = document.getElementById("detail");
const summarizeBtn = document.getElementById("summarizeBtn");
const clearBtn = document.getElementById("clearBtn");
const downloadBtn = document.getElementById("downloadBtn");
const fileInput = document.getElementById("fileInput");
const dropZone = document.getElementById("dropZone");
const transcript = document.getElementById("transcript");
const inputStats = document.getElementById("inputStats");
const result = document.getElementById("result");
const resultMeta = document.getElementById("resultMeta");
const message = document.getElementById("message");

let currentSummary = "";
let currentModel = "";

async function checkHealth() {
  try {
    const res = await fetch("/api/health");
    if (!res.ok) throw new Error("服务异常");
    const data = await res.json();
    currentModel = data.model || "";
    serviceStatus.textContent = currentModel || "在线";
    serviceStatus.className = "serviceStatus ok";
  } catch {
    serviceStatus.textContent = "离线";
    serviceStatus.className = "serviceStatus bad";
  }
}

async function summarize() {
  const text = transcript.value.trim();
  if (!text) {
    setMessage("请先上传或粘贴会议文本", true);
    transcript.focus();
    return;
  }

  summarizeBtn.disabled = true;
  result.className = "result loading";
  result.textContent = "正在生成会议纪要...";
  resultMeta.textContent = "生成中";
  setMessage("正在调用本地模型整理会议纪要。", false);

  try {
    const res = await fetch("/api/summarize", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        meeting_name: meetingName.value.trim(),
        language: language.value,
        detail: detail.value,
        text,
      }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || "生成失败");
    currentSummary = data.summary || "";
    currentModel = data.model || currentModel;
    result.className = "result";
    result.innerHTML = renderMarkdown(currentSummary);
    resultMeta.textContent = currentModel ? `模型：${currentModel}` : "已生成";
    setMessage("会议纪要已生成。", false);
  } catch (err) {
    currentSummary = "";
    result.className = "result empty";
    result.textContent = err.message || "生成失败";
    resultMeta.textContent = "生成失败";
    setMessage(err.message || "生成失败", true);
  } finally {
    summarizeBtn.disabled = false;
  }
}

function renderMarkdown(markdown) {
  if (!window.marked) {
    return `<pre>${escapeHTML(markdown)}</pre>`;
  }
  marked.setOptions({
    breaks: true,
    gfm: true,
  });
  return stripUnsafeHTML(marked.parse(markdown));
}

function stripUnsafeHTML(html) {
  const template = document.createElement("template");
  template.innerHTML = html;
  template.content.querySelectorAll("script, iframe, object, embed, link, style").forEach((node) => node.remove());
  template.content.querySelectorAll("*").forEach((node) => {
    [...node.attributes].forEach((attr) => {
      const name = attr.name.toLowerCase();
      const value = attr.value.trim().toLowerCase();
      if (name.startsWith("on") || value.startsWith("javascript:")) {
        node.removeAttribute(attr.name);
      }
    });
  });
  return template.innerHTML;
}

function escapeHTML(value) {
  return value.replace(/[&<>"']/g, (char) => ({
    "&": "&amp;",
    "<": "&lt;",
    ">": "&gt;",
    '"': "&quot;",
    "'": "&#39;",
  })[char]);
}

async function loadFile(file) {
  if (!file) return;
  if (file.size > 16 * 1024 * 1024) {
    setMessage("文件不能超过 16MB", true);
    return;
  }
  const name = file.name.toLowerCase();
  const supported = [".txt", ".md", ".markdown", ".vtt", ".rtf", ".doc", ".docx"].some((ext) => name.endsWith(ext));
  if (!supported) {
    setMessage("请上传 .txt、.md、.vtt、.rtf、.doc 或 .docx 文件", true);
    return;
  }

  setMessage(`正在提取 ${file.name} 的文字...`, false);
  try {
    const form = new FormData();
    form.append("file", file);
    const res = await fetch("/api/extract", {
      method: "POST",
      body: form,
    });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || "提取文字失败");
    transcript.value = data.text || "";
    updateStats();
    if (!meetingName.value.trim()) {
      meetingName.value = file.name.replace(/\.(txt|md|markdown|vtt|rtf|docx?)$/i, "");
    }
    setMessage(`已从 ${file.name} 提取 ${Number(data.chars || transcript.value.length).toLocaleString("zh-CN")} 字`, false);
  } catch (err) {
    setMessage(err.message || "提取文字失败", true);
  }
}

function downloadSummary() {
  if (!currentSummary.trim()) {
    setMessage("还没有可下载的会议纪要", true);
    return;
  }
  const title = meetingName.value.trim() || "会议纪要";
  const blob = new Blob([currentSummary], { type: "text/markdown;charset=utf-8" });
  const link = document.createElement("a");
  link.href = URL.createObjectURL(blob);
  link.download = `${title}.md`;
  link.click();
  URL.revokeObjectURL(link.href);
}

function clearAll() {
  transcript.value = "";
  currentSummary = "";
  result.className = "result empty";
  result.textContent = "会议纪要会显示在这里";
  resultMeta.textContent = "等待生成";
  updateStats();
  setMessage("", false);
}

function updateStats() {
  const count = transcript.value.trim().length;
  inputStats.textContent = `${count.toLocaleString("zh-CN")} 字`;
}

function setMessage(text, isError) {
  message.textContent = text;
  message.className = isError ? "message error" : "message";
}

summarizeBtn.addEventListener("click", summarize);
clearBtn.addEventListener("click", clearAll);
downloadBtn.addEventListener("click", downloadSummary);
transcript.addEventListener("input", updateStats);
fileInput.addEventListener("change", () => loadFile(fileInput.files[0]));

dropZone.addEventListener("dragover", (event) => {
  event.preventDefault();
  dropZone.classList.add("dragging");
});
dropZone.addEventListener("dragleave", () => dropZone.classList.remove("dragging"));
dropZone.addEventListener("drop", (event) => {
  event.preventDefault();
  dropZone.classList.remove("dragging");
  loadFile(event.dataTransfer.files[0]);
});

checkHealth();
updateStats();
