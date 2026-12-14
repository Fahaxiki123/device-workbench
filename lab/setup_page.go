package lab

// Native fragment links only. This guide never starts a listener, selects a
// device, queries a dataset or declares an acceptance step complete.
const operatorSetupNavigation = `<nav id="setup-navigation" aria-labelledby="setup-title">
<h2 id="setup-title">首次配置：让自定义终端上报进入自建表</h2>
<p>仅用于本机模拟。按顺序操作，先保存入库映射再送帧。</p>
<ol>
<li><a href="#setup-table">新建表和字段</a></li>
<li><a href="#setup-template">预览并保存报文模板</a></li>
<li><a href="#setup-listener">启动监听，先不送帧</a></li>
<li><a href="#setup-bind">绑定终端、字段和目标表</a></li>
<li><a href="#setup-submit">手动送出合成帧一次</a></li>
<li><a href="#setup-query">查入库、看趋势、导出</a></li>
<li><a href="#setup-receipt">核验模拟控制回执</a></li>
</ol>
<p>没有查到时，先<a href="#setup-health">检查监听和入库状态</a>。送出不是入库，模拟回执不代表真机动作。</p>
</nav>`
