import { createRouter, createWebHashHistory } from "vue-router";
import { useUserStore } from "../stores/user";

const router = createRouter({
  history: createWebHashHistory(),
  scrollBehavior: () => ({ top: 0 }),
  routes: [
    { path: "/", name: "home", component: () => import("../views/HomeView.vue"), meta: { title: "优选商城" } },
    { path: "/category", name: "category", component: () => import("../views/CategoryView.vue"), meta: { title: "商品分类" } },
    { path: "/cart", name: "cart", component: () => import("../views/CartView.vue"), meta: { title: "购物车" } },
    { path: "/profile", name: "profile", component: () => import("../views/ProfileView.vue"), meta: { title: "个人中心", requiresAuth: true } },
    { path: "/search", name: "search", component: () => import("../views/SearchView.vue"), meta: { title: "搜索", hideTabbar: true } },
    { path: "/profile/edit", name: "profile-edit", component: () => import("../views/ProfileEditView.vue"), meta: { title: "编辑资料", hideTabbar: true, requiresAuth: true } },
    { path: "/product/:id", name: "product-detail", component: () => import("../views/ProductDetailView.vue"), meta: { title: "商品详情", hideTabbar: true } },
    { path: "/login", name: "login", component: () => import("../views/LoginView.vue"), meta: { title: "登录", hideTabbar: true } },
    { path: "/reset-password", name: "reset-password", component: () => import("../views/ResetPasswordView.vue"), meta: { title: "重置密码", hideTabbar: true } },
    { path: "/register", name: "register", component: () => import("../views/RegisterView.vue"), meta: { title: "注册", hideTabbar: true } },
    { path: "/orders", name: "orders", component: () => import("../views/OrderListView.vue"), meta: { title: "我的订单", hideTabbar: true, requiresAuth: true } },
    { path: "/orders/:id", name: "order-detail", component: () => import("../views/OrderDetailView.vue"), meta: { title: "订单详情", hideTabbar: true, requiresAuth: true } },
    { path: "/pay/:id", name: "pay", component: () => import("../views/PayView.vue"), meta: { title: "收银台", hideTabbar: true, requiresAuth: true } },
    { path: "/review/:id", name: "review", component: () => import("../views/ReviewView.vue"), meta: { title: "评价订单", hideTabbar: true, requiresAuth: true } },
    { path: "/address", name: "address", component: () => import("../views/AddressListView.vue"), meta: { title: "收货地址", hideTabbar: true, requiresAuth: true } },
    { path: "/address/edit", name: "address-edit", component: () => import("../views/AddressEditView.vue"), meta: { title: "编辑地址", hideTabbar: true, requiresAuth: true } },
    { path: "/checkout", name: "checkout", component: () => import("../views/CheckoutView.vue"), meta: { title: "确认订单", hideTabbar: true, requiresAuth: true } },
    { path: "/coupons", name: "coupons", component: () => import("../views/CouponView.vue"), meta: { title: "优惠券", hideTabbar: true, requiresAuth: true } },
    { path: "/service", name: "service", component: () => import("../views/ServiceView.vue"), meta: { title: "客服与帮助", hideTabbar: true, requiresAuth: true } },
    { path: "/notifications", name: "notifications", component: () => import("../views/NotificationsView.vue"), meta: { title: "消息通知", hideTabbar: true, requiresAuth: true } },
    {
      path: "/admin",
      component: () => import("../layouts/AdminLayout.vue"),
      meta: { requiresAuth: true, hideTabbar: true },
      children: [
        { path: "", name: "admin-dashboard", component: () => import("../views/admin/DashboardView.vue"), meta: { title: "概览" } },
        { path: "users", name: "admin-users", component: () => import("../views/admin/UsersView.vue"), meta: { title: "用户管理" } },
        { path: "roles", name: "admin-roles", component: () => import("../views/admin/RolesView.vue"), meta: { title: "角色管理" } },
        { path: "products", name: "admin-products", component: () => import("../views/admin/ProductsView.vue"), meta: { title: "商品管理" } },
        { path: "categories", name: "admin-categories", component: () => import("../views/admin/CategoriesView.vue"), meta: { title: "分类管理" } },
        { path: "orders", name: "admin-orders", component: () => import("../views/admin/OrdersView.vue"), meta: { title: "订单管理" } },
        { path: "support", name: "admin-support", component: () => import("../views/admin/SupportView.vue"), meta: { title: "客服管理" } },
        { path: "coupons", name: "admin-coupons", component: () => import("../views/admin/CouponsView.vue"), meta: { title: "优惠券管理" } },
        { path: "notifications", name: "admin-notifications", component: () => import("../views/admin/NotificationsView.vue"), meta: { title: "通知管理" } },
        { path: "reviews", name: "admin-reviews", component: () => import("../views/admin/ReviewsView.vue"), meta: { title: "评价管理" } },
        { path: "permissions", name: "admin-permissions", component: () => import("../views/admin/PermissionsView.vue"), meta: { title: "权限管理" } },
      ],
    },
    { path: "/:pathMatch(.*)*", redirect: { name: "home" } },
  ],
});

router.beforeEach((to) => {
  const userStore = useUserStore();
  if (to.meta.requiresAuth && !userStore.isLoggedIn) {
    return { name: "login", query: { redirect: to.fullPath } };
  }
  if (to.path.startsWith("/admin")) {
    if (!userStore.isLoggedIn) return { name: "login", query: { redirect: to.fullPath } };
    if (!userStore.isAdmin) return { name: "home" };
  }
  return;
});

router.afterEach((to) => {
  document.title = String(to.meta.title || "优选商城");
});

export default router;
