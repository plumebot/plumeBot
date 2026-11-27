<template>
  <div id="nav-scrim" :class="{ on: navOpen }" @click="$emit('close')"></div>
  <aside id="app-bar" :class="{ open: navOpen }">
    <div class="brand">
      <img src="/static/seraph-avatar.webp" alt="PlumeBot">
      <div><b>PlumeBot</b><small>ANGEL CONSOLE</small></div>
    </div>

    <nav id="main-nav">
      <div class="nav-group">记忆与对话</div>
      <a class="nv" :class="{ active: activeTab === 'history' }" @click="selectTab('history')"><svg class="ico"><use href="#i-chat"/></svg>对话历史</a>
      <a class="nv" :class="{ active: activeTab === 'profile' }" @click="selectTab('profile')"><svg class="ico"><use href="#i-group"/></svg>群画像</a>
      <a class="nv" :class="{ active: activeTab === 'jargon' }" @click="selectTab('jargon')"><svg class="ico"><use href="#i-hash"/></svg>黑话</a>
      <a class="nv" :class="{ active: activeTab === 'facts' }" @click="selectTab('facts')"><svg class="ico"><use href="#i-note"/></svg>成员事实</a>

      <div class="nav-group">行为与灵魂</div>
      <a class="nv" :class="{ active: activeTab === 'cfg' }" @click="selectTab('cfg')"><svg class="ico"><use href="#i-sliders"/></svg>群配置</a>
      <a class="nv" :class="{ active: activeTab === 'persona' }" @click="selectTab('persona')"><svg class="ico"><use href="#i-spark"/></svg>人格</a>
      <a class="nv" :class="{ active: activeTab === 'state' }" @click="selectTab('state')"><svg class="ico"><use href="#i-pulse"/></svg>运行态</a>

      <div class="nav-group">系统</div>
      <a class="nv" :class="{ active: activeTab === 'logs' }" @click="selectTab('logs')"><svg class="ico"><use href="#i-log"/></svg>日志</a>
      <a class="nv" :class="{ active: activeTab === 'system' }" @click="selectTab('system')"><svg class="ico"><use href="#i-update"/></svg>系统更新</a>
      <a class="nv" :class="{ active: activeTab === 'pwd' }" @click="selectTab('pwd')"><svg class="ico"><use href="#i-lock"/></svg>修改密码</a>
    </nav>

    <div class="side-user">
      <div class="u-ava" id="who-ava">{{ avatarChar }}</div>
      <div class="u-meta">
        <span id="whoami">{{ username }}</span>
        <span class="u-role">守护者 · Admin</span>
      </div>
      <a class="logout" @click="$emit('logout')" title="退出登录"><svg class="ico"><use href="#i-out"/></svg></a>
    </div>
  </aside>
</template>

<script setup>
import { computed } from 'vue'

const props = defineProps({
  activeTab: {
    type: String,
    required: true,
  },
  username: {
    type: String,
    default: '管理员',
  },
  navOpen: {
    type: Boolean,
    default: false,
  },
})

const emit = defineEmits(['select', 'logout', 'close'])

const avatarChar = computed(() => String(props.username || 'P').charAt(0).toUpperCase())

function selectTab(tab) {
  emit('select', tab)
  emit('close')
}
</script>
