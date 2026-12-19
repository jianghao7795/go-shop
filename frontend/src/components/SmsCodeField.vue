<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from "vue";
import { showToast } from "vant";
import http from "../lib/http";
import { errMsg } from "../lib/errmsg";

const props = defineProps<{ mobile: string; purpose: "login" | "bind"; password?: string }>();
const code = defineModel<string>({ required: true });
const requestId = defineModel<string>("requestId", { required: true });
const sending = ref(false);
const remaining = ref(0);
let timer: ReturnType<typeof setInterval> | undefined;
let revision = 0;

function reset() {
  revision++;
  clearInterval(timer);
  sending.value = false;
  remaining.value = 0;
  code.value = "";
  requestId.value = "";
}
watch(() => [props.mobile, props.password], reset, { flush: "sync" });
onBeforeUnmount(() => { revision++; clearInterval(timer); });

async function send() {
  if (sending.value || remaining.value) return;
  if (!/^1[3-9][0-9]{9}$/.test(props.mobile)) {
    showToast("请输入正确的 11 位手机号");
    return;
  }
  if (props.purpose === "bind" && !props.password) {
    showToast("请输入当前密码");
    return;
  }
  const attempt = ++revision;
  sending.value = true;
  try {
    const binding = props.purpose === "bind";
    const url = binding ? "/api/profile/mobile/send" : "/api/login/sms/send";
    const payload = binding ? { mobile: props.mobile, password: props.password } : { mobile: props.mobile };
    const { data } = await http.post<{ requestId: string; retryAfter: number; message: string }>(url, payload);
    if (attempt !== revision) return;
    code.value = "";
    requestId.value = data.requestId;
    remaining.value = data.retryAfter;
    const until = Date.now() + data.retryAfter * 1000;
    timer = setInterval(() => {
      remaining.value = Math.max(0, Math.ceil((until - Date.now()) / 1000));
      if (!remaining.value) clearInterval(timer);
    }, 1000);
    showToast(data.message);
  } catch (err) {
    if (attempt === revision) showToast(errMsg(err, "短信服务暂不可用"));
  } finally {
    if (attempt === revision) sending.value = false;
  }
}
</script>

<template>
  <van-field v-model="code" name="smsCode" label="验证码" placeholder="6 位数字" inputmode="numeric"
    autocomplete="one-time-code" maxlength="6" :rules="[{ pattern: /^[0-9]{6}$/, required: true, message: '请输入 6 位验证码' }]">
    <template #button>
      <van-button size="small" native-type="button" plain type="primary" :loading="sending" :disabled="remaining > 0" @click="send">
        {{ remaining ? remaining + ' 秒后重发' : '获取验证码' }}
      </van-button>
    </template>
  </van-field>
</template>
