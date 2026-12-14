package lab

const trendChartScript = `
function renderDeviceTrend(container,data){
  const ns='http://www.w3.org/2000/svg';
  const svg=(tag,attrs={})=>{
    const el=document.createElementNS(ns,tag);
    for(const [k,v] of Object.entries(attrs))el.setAttribute(k,String(v));
    return el;
  };
  const html=tag=>document.createElement(tag), chart=svg('svg',{viewBox:'0 0 614 164',width:'614',role:'img','aria-label':'有样本区段的平均值趋势；缺测留空'});
  chart.style.cssText='display:block;width:100%;height:auto;background:#f5f9fa;border-radius:8px;margin:12px 0';
  const title=html('h4');title.textContent=data.column.label+' · 每 '+data.stepMinutes+' 分钟均值';
  const format=v=>new Intl.NumberFormat('zh-CN',{maximumSignificantDigits:10}).format(v);
  const instant=s=>s.replace('T',' ').replace('Z','');
  const meanValues=data.points.map(p=>p.mean).filter(Number.isFinite);
  let chartOrEmpty, range;
  if(meanValues.length){
    const maxAbs=Math.max(1,...meanValues.map(Math.abs)),norm=meanValues.map(v=>v/maxAbs),
      min=Math.min(...norm),max=Math.max(...norm);
    let path='',continuous=false,dots=[];
    for(let i=0;i<data.points.length;i++){
      const value=data.points[i].mean;
      if(!Number.isFinite(value)){continuous=false;continue;}
      const x=12+590*(data.points.length===1?0.5:i/(data.points.length-1)),
        y=max===min?82:147-130*(value/maxAbs-min)/(max-min);
      path+=(continuous?' L':' M')+x.toFixed(2)+' '+y.toFixed(2);
      continuous=true;
      dots.push(svg('circle',{cx:x,cy:y,r:3,fill:'#095c69'}));
    }
    chart.append(svg('path',{d:path.trim(),fill:'none',stroke:'#16879a','stroke-width':2.5}),...dots);
    chartOrEmpty=chart;
    range=html('small');
    range.textContent='读数范围 '+format(Math.min(...meanValues))+' 至 '+format(Math.max(...meanValues))+
      ' · '+instant(data.points[0].from)+' 至 '+instant(data.points.at(-1).to)+'（UTC）';
  }else{
    chartOrEmpty=html('p');chartOrEmpty.textContent='该时间段没有可用的数值样本。';
  }
  const details=html('details'), caption=html('summary'), list=html('ul');
  caption.textContent='查看每段样本与均值（UTC）';
  for(const point of data.points){
    const row=html('li');
    row.textContent=instant(point.from)+' 至 '+instant(point.to)+'：'+
      (Number.isFinite(point.mean)?format(point.mean):'缺测')+'（'+point.samples+' 样本 / '+point.rows+' 条记录）';
    list.append(row);
  }
  details.append(caption,list);
  container.replaceChildren(title,chartOrEmpty,...(range?[range]:[]),details);
}
`
