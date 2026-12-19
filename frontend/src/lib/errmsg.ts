export function httpErrorResponse(err: unknown): { status?: number; message?: string } | undefined {
  if (typeof err !== "object" || err === null || !("response" in err)) return;
  const response = err.response;
  if (typeof response !== "object" || response === null) return;

  const status = "status" in response && typeof response.status === "number" ? response.status : undefined;
  const data = "data" in response ? response.data : undefined;
  const message = typeof data === "object" && data !== null && "message" in data && typeof data.message === "string"
    ? data.message
    : undefined;
  return { status, message };
}

// errMsg 从 axios 错误中取出后端返回的 message，取不到时回退到给定提示。
export function errMsg(err: unknown, fallback: string): string {
  return httpErrorResponse(err)?.message || fallback;
}
