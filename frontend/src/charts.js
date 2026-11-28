// ECharts 按需引入：仅注册折线/柱状/饼图与必要组件，控制打包体积。
// 颜色取自 TDesign CSS 变量，深浅色模式自动适配；主题切换时通过
// aiformly:theme-change 事件由页面触发重渲染。
import { use } from 'echarts/core'
import * as echarts from 'echarts/core'
import { CanvasRenderer } from 'echarts/renderers'
import { LineChart, BarChart, PieChart } from 'echarts/charts'
import {
  GridComponent,
  TooltipComponent,
  LegendComponent,
} from 'echarts/components'

use([CanvasRenderer, LineChart, BarChart, PieChart, GridComponent, TooltipComponent, LegendComponent])

export { echarts }

// 读取 TDesign CSS 变量（随 theme-mode 切换）
function cssVar(name, fallback) {
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim()
  return v || fallback
}

// 图表配色与文本样式（每次取值以适配当前主题）
export function chartTheme() {
  return {
    brand: cssVar('--td-brand-color', '#0052d9'),
    brandLight: cssVar('--td-brand-color-6', '#266fe8'),
    success: cssVar('--td-success-color', '#2ba471'),
    warning: cssVar('--td-warning-color', '#e37318'),
    error: cssVar('--td-error-color', '#d54941'),
    textPrimary: cssVar('--td-text-color-primary', 'rgba(0,0,0,.9)'),
    textSecondary: cssVar('--td-text-color-secondary', 'rgba(0,0,0,.6)'),
    textPlaceholder: cssVar('--td-text-color-placeholder', 'rgba(0,0,0,.4)'),
    border: cssVar('--td-component-stroke', '#e7e7e7'),
    container: cssVar('--td-bg-color-container', '#fff'),
    palette: [
      cssVar('--td-brand-color', '#0052d9'),
      cssVar('--td-success-color', '#2ba471'),
      cssVar('--td-warning-color', '#e37318'),
      cssVar('--td-error-color', '#d54941'),
      cssVar('--td-brand-color-8', '#8f99fb'),
      cssVar('--td-success-color-6', '#64a99e'),
      cssVar('--td-warning-color-6', '#f5ba62'),
      cssVar('--td-error-color-6', '#f07f8c'),
    ],
  }
}

// 通用文本/坐标轴样式
export function axisStyle() {
  const t = chartTheme()
  return {
    axisLine: { lineStyle: { color: t.border } },
    axisLabel: { color: t.textSecondary },
    splitLine: { lineStyle: { color: t.border } },
    axisTick: { show: false },
  }
}

export function tooltipStyle() {
  const t = chartTheme()
  return {
    backgroundColor: t.container,
    borderColor: t.border,
    textStyle: { color: t.textPrimary },
  }
}
