import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { after, test } from "node:test";
import { setImmediate as nextTurn } from "node:timers/promises";
import { closeDom, compile, componentCode, read, vant, vue } from "./vueDom.mjs";

const require = createRequire(import.meta.url);
const views = Object.fromEntries(["ProfileView", "OrderListView", "OrderDetailView"].map(name => [name, componentCode("views/" + name + ".vue")]));
const reads = compile(read("lib/orderReads.ts"));
const statuses = compile(read("lib/orders.ts"));
const settle = async () => { await nextTurn(); await vue.nextTick(); };
after(closeDom);

function fixture(t) {
  const orders = [1, 2].map(id => ({ id, orderNo: "SHOP-" + id, status: "pending", aftersaleStatus: "", amount: 10, items: [], createdAt: "2025-01-01" }));
  const unread = new Set(orders.map(order => order.id));
  const receipts = [];
  const route = vue.reactive({ params: {}, query: {} });
  const user = vue.reactive({ token: "test-token", isLoggedIn: true, displayName: "Alice" });
  const host = document.createElement("div");
  document.body.append(host);
  let app;
  t.after(() => { app?.unmount(); host.remove(); });

  const api = {
    list({ status, page }) {
      const filtered = orders.filter(order => !status || order.status === status);
      return { data: { items: filtered.slice(page - 1, page), total: filtered.length } };
    },
    async get(url, config) {
      if (url === "/api/orders/counts") {
        assert.equal(config.params.unread, true);
        assert.equal(config.headers.Authorization, "Bearer test-token");
        return { data: { total: unread.size, byStatus: { pending: unread.size } } };
      }
      if (url === "/api/orders") return api.list(config.params);
      const order = orders.find(item => url === "/api/orders/" + item.id);
      assert.ok(order, url);
      return { data: order };
    },
    async put(url, { items }, config) {
      assert.equal(url, "/api/orders/read");
      assert.equal(config.headers.Authorization, "Bearer test-token");
      for (const item of items) {
        assert.ok(host.textContent.includes("SHOP-" + item.id), "order must be rendered before acknowledgment");
        assert.deepEqual(item, { id: item.id, status: "pending", aftersaleStatus: "" });
        unread.delete(item.id);
      }
      receipts.push(items.map(item => item.id));
      return { status: 204 };
    },
  };
  const mocks = {
    "./http": api, "../lib/http": api,
    "../stores/user": { useUserStore: () => user },
    "../stores/notification": { useNotificationStore: () => ({ unread: 0 }) },
    "../lib/avatar": { avatarSrc: () => "" },
    "../lib/errmsg": { errMsg: () => "" },
    "../components/AftersaleForm.vue": { render: () => null },
    "vue-router": { useRoute: () => route, useRouter: () => ({}) },
  };
  function evaluate(code) {
    const mod = { exports: {} };
    const load = id => Object.hasOwn(mocks, id) ? mocks[id] : require(id);
    new Function("require", "module", "exports", "testEnv", code.replaceAll("import.meta.env", "testEnv"))(load, mod, mod.exports, {});
    return mod.exports;
  }
  mocks["../lib/orders"] = evaluate(statuses);
  mocks["../lib/orderReads"] = evaluate(reads);
  async function open(name, { params = {}, query = {} } = {}) {
    app?.unmount();
    route.params = params;
    route.query = query;
    app = vue.createApp(evaluate(views[name]).default);
    app.use(vant);
    app.mount(host);
    await settle();
  }
  const badge = (selector, root = host) => root.querySelector(selector)?.textContent ?? null;
  function tabBadge(title) {
    const tab = [...host.querySelectorAll('[role="tab"]')].find(node => node.textContent.startsWith(title));
    assert.ok(tab, title);
    return badge(".van-badge", tab);
  }
  return { api, orders, receipts, route, host, open, badge, tabBadge };
}

test("order list and profile badges count only pages that have not been viewed", async t => {
  const f = fixture(t);
  await f.open("ProfileView");
  assert.equal(f.badge(".all-orders-count"), "2");
  assert.equal(f.badge(".van-grid-item .van-badge"), "2");

  await f.open("OrderListView", { query: { status: "pending" } });
  assert.deepEqual(f.receipts, [[1]]);
  assert.equal(f.tabBadge("全部"), "1");
  assert.equal(f.tabBadge("待付款"), "1");
  f.host.querySelector(".load-more button").click();
  await settle();
  assert.deepEqual(f.receipts, [[1], [2]]);
  assert.equal(f.tabBadge("全部"), null);
  assert.equal(f.tabBadge("待付款"), null);

  await f.open("ProfileView");
  assert.equal(f.badge(".all-orders-count"), null);
  assert.equal(f.badge(".van-grid-item .van-badge"), null);
});

test("opening order details clears only that order and a second visit preserves the count", async t => {
  const f = fixture(t);
  for (const [id, expected] of [[1, "1"], [1, "1"], [2, null]]) {
    await f.open("OrderDetailView", { params: { id: String(id) } });
    assert.ok(f.host.textContent.includes("SHOP-" + id));
    await f.open("ProfileView");
    assert.equal(f.badge(".all-orders-count"), expected);
  }
});

test("a failed list request or a late result from another tab leaves its badges visible", async t => {
  const f = fixture(t);
  f.api.list = async () => { throw new Error("offline"); };
  await f.open("OrderListView", { query: { status: "pending" } });
  assert.ok(f.host.textContent.includes("订单加载失败"));
  assert.equal(f.tabBadge("待付款"), "2");

  let finish;
  f.api.list = ({ status }) => status === "pending"
    ? new Promise(resolve => { finish = resolve; })
    : { data: { items: [], total: 0 } };
  const retry = [...f.host.querySelectorAll("button")].find(button => button.textContent.includes("重新加载"));
  retry.click();
  await settle();
  f.route.query.status = "shipped";
  await settle();
  finish({ data: { items: f.orders, total: 2 } });
  await settle();
  assert.ok(f.host.textContent.includes("暂无相关订单"));
  assert.equal(f.tabBadge("全部"), "2");
  assert.equal(f.tabBadge("待付款"), "2");
  assert.deepEqual(f.receipts, []);
});
