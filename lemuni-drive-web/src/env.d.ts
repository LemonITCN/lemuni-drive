/// <reference types="vite/client" />
declare module '*.vue' {
  import type { DefineComponent } from 'vue'
  const component: DefineComponent<object, object, any>
  export default component
}

// hls.js 的精简版入口没有单独的类型声明，接口与完整版相同
declare module 'hls.js/light' {
  export { default } from 'hls.js'
  export * from 'hls.js'
}
