<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { showToast } from "vant";
import http from "../../lib/http";
import { errMsg } from "../../lib/errmsg";

interface AdminUser {
  id: number;
  username: string;
  nickname: string;
  mobile: string;
  status: number;
}

interface Role {
  id: number;
  name: string;
}

const list = ref<AdminUser[]>([]);
const total = ref(0);
const page = ref(1);
const pageSize = 20;
const totalPages = computed(() => Math.ceil(total.value / pageSize));

const roles = ref<Role[]>([]);
const showAssign = ref(false);
const assignLoading = ref(false);
const savingRoles = ref(false);
const currentUser = ref<AdminUser | null>(null);
const selectedRoleIds = ref<number[]>([]);
const showResetPwd = ref(false);
const resetPwdUser = ref<AdminUser | null>(null);
const resetPwd = ref("");
const resetCode = ref("");
const issuingCode = ref(false);

async function issueResetCode() {
  const user = resetPwdUser.value;
  if (!user || issuingCode.value) return;
  issuingCode.value = true;
  try {
    const { data } = await http.post<{ code: string }>("/api/admin/users/" + user.id + "/password-reset-code");
    if (showResetPwd.value && resetPwdUser.value?.id === user.id) resetCode.value = data.code;
  } catch (err) {
    showToast(errMsg(err, "生成重置码失败"));
  } finally {
    issuingCode.value = false;
  }
}

async function load() {
  const res = await http.get<{ items: AdminUser[]; total: number }>("/api/admin/users", { params: { page: page.value, pageSize } });
  list.value = res.data.items;
  total.value = res.data.total;
}

function changePage(p: number) {
  page.value = p;
  load();
}

async function toggleStatus(u: AdminUser) {
  const next = u.status === 1 ? 0 : 1;
  await http.put("/api/admin/users/" + u.id + "/status", { status: next });
  showToast("已更新");
  load();
}

async function openAssign(u: AdminUser) {
  currentUser.value = u;
  showAssign.value = true;
  assignLoading.value = true;
  try {
    const [rolesRes, userRolesRes] = await Promise.all([
      http.get<Role[]>("/api/admin/roles"),
      http.get<{ roleIds: number[] }>("/api/admin/users/" + u.id + "/roles"),
    ]);
    roles.value = rolesRes.data;
    selectedRoleIds.value = [...(userRolesRes.data.roleIds || [])];
  } catch {
    showToast("加载失败");
    showAssign.value = false;
  } finally {
    assignLoading.value = false;
  }
}

function toggleRole(id: number) {
  const idx = selectedRoleIds.value.indexOf(id);
  if (idx >= 0) selectedRoleIds.value.splice(idx, 1);
  else selectedRoleIds.value.push(id);
}

async function submitAssign() {
  if (!currentUser.value) return;
  savingRoles.value = true;
  try {
    await http.put("/api/admin/users/" + currentUser.value.id + "/roles", {
      roleIds: [...selectedRoleIds.value],
    });
    showToast("已更新");
    showAssign.value = false;
  } catch (err) {
    showToast(errMsg(err, "保存失败"));
  } finally {
    savingRoles.value = false;
  }
}

function openResetPwd(u: AdminUser) {
  resetPwdUser.value = u;
  resetCode.value = "";
  resetPwd.value = "";
  showResetPwd.value = true;
}

async function submitResetPwd() {
  if (!resetPwdUser.value) return;
  try {
    await http.put("/api/admin/users/" + resetPwdUser.value.id + "/password", {
      password: resetPwd.value,
    });
    showToast("密码已重置");
    showResetPwd.value = false;
  } catch (err) {
    showToast(errMsg(err, "重置失败"));
  }
}

onMounted(load);
</script>

<template>
  <div class="admin-page">
    <h2>用户管理</h2>
    <table class="admin-table">
      <thead><tr><th>ID</th><th>用户名</th><th>昵称</th><th>手机号</th><th>状态</th><th>操作</th></tr></thead>
      <tbody>
        <tr v-for="u in list" :key="u.id">
          <td>{{ u.id }}</td><td>{{ u.username }}</td><td>{{ u.nickname || "-" }}</td>
          <td>{{ u.mobile || "-" }}</td>
          <td>{{ u.status === 1 ? "正常" : "禁用" }}</td>
          <td class="admin-ops">
            <van-button size="small" @click="openAssign(u)">分配角色</van-button>
            <van-button size="small" @click="toggleStatus(u)">{{ u.status === 1 ? "禁用" : "启用" }}</van-button>
            <van-button size="small" type="warning" @click="openResetPwd(u)">重置密码</van-button>
          </td>
        </tr>
      </tbody>
    </table>
    <div class="pagination" v-if="totalPages > 1">
      <van-button size="small" :disabled="page <= 1" @click="changePage(page - 1)">上一页</van-button>
      <span>{{ page }} / {{ totalPages }}（共 {{ total }} 条）</span>
      <van-button size="small" :disabled="page >= totalPages" @click="changePage(page + 1)">下一页</van-button>
    </div>

    <van-popup v-model:show="showAssign" position="bottom" round>
      <div class="form-popup">
        <h3>分配角色 - {{ currentUser?.username }}</h3>
        <van-loading v-if="assignLoading" class="loading" color="#ff4d67" />
        <div v-else class="role-checks">
          <van-checkbox
            v-for="r in roles"
            :key="r.id"
            :model-value="selectedRoleIds.includes(r.id)"
            @click="toggleRole(r.id)"
          >{{ r.name }}</van-checkbox>
        </div>
        <div class="form-actions">
          <van-button block type="primary" :loading="savingRoles" @click="submitAssign">保存</van-button>
        </div>
      </div>
    </van-popup>

    <van-popup v-model:show="showResetPwd" position="bottom" round @closed="resetPwd = ''; resetCode = ''">
      <div class="form-popup">
        <h3>重置密码 - {{ resetPwdUser?.username }}</h3>
        <p>核实用户身份后，可生成 15 分钟有效的一次性重置码，交给用户自行设置新密码。</p>
        <van-button block :loading="issuingCode" @click="issueResetCode">{{ resetCode ? '重新生成重置码' : '生成重置码' }}</van-button>
        <van-field v-if="resetCode" :model-value="resetCode" label="重置码" readonly @focus="($event.target as HTMLInputElement).select()" />
        <van-field v-model="resetPwd" type="password" label="新密码" placeholder="6-20 位" />
        <div class="form-actions">
          <van-button block type="primary" @click="submitResetPwd">确认重置</van-button>
        </div>
      </div>
    </van-popup>
  </div>
</template>

<style scoped>
.role-checks {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 16px;
}
</style>
