import { HistoryOutlined } from "@ant-design/icons";
import type { RecentProps } from "./Recent";
import { lazy, Suspense, useState } from "react";
import { Button, Drawer, Modal, Spin } from "antd";
import type { SelectedQaProps } from "./index";

const SelectedQa = lazy(() => import("./index"));
export function SelectedQaDialog(props: SelectedQaProps) {
  return <Suspense fallback={<Modal open onCancel={props.close} footer={null}><Spin/></Modal>}>
    <SelectedQa {...props}/>
  </Suspense>;
}

export default function SelectedQaEntry(props: Omit<SelectedQaProps, "close">) {
  const [open, setOpen] = useState(false);
  return <>
    <Button size="small" type="link" onClick={() => props.current() && setOpen(true)}>{props.zh ? "仅问所选" : "Ask selected"}</Button>
    {open && <SelectedQaDialog {...props} close={() => setOpen(false)}/>}
  </>;
}

const Recent = lazy(() => import("./Recent"));

export function RecentList(props: RecentProps) {
  return <Suspense fallback={<Spin/>}><Recent key={props.dataset} {...props}/></Suspense>;
}

export function RecentEntry(props: RecentProps) {
  const [open, setOpen] = useState(false);
  const label = props.zh ? "近期问答" : "Recent Q&A";
  return <>
    <Button type="text" icon={<HistoryOutlined aria-hidden/>} onClick={() => setOpen(true)}>{label}</Button>
    <Drawer open={open} width={600} title={label} onClose={() => setOpen(false)}>
      {open && <RecentList {...props} onAccessFailure={() => { setOpen(false); props.onAccessFailure(); }}/>}
    </Drawer>
  </>;
}
