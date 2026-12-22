import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { useLocation } from "react-router-dom";
import { isLocalLikeRuntimeMode, getRuntimeMode } from "@/runtime/mode";
import { getPythonComponents } from "../api/systemDependencies";
import { PYTHON_COMPONENTS_CHANGED_EVENT, usePythonComponentTask, pythonComponentTaskBusy, reconcileRAGActivation } from "../store/pythonComponentTask";

type Availability = "checking" | "ready" | "missing" | "error";
const RAGComponentContext = createContext<{ availability: Availability; refresh: () => void }>({
  availability: "ready", refresh: () => {},
});

export function RAGComponentProvider({ children }: { children: ReactNode }) {
  const [availability, setAvailability] = useState<Availability>("checking");
  const requestId = useRef(0);
  const { pathname } = useLocation();
  const { phase, verification } = usePythonComponentTask();
  const lastVerification = useRef(verification);
  const refresh = useCallback(async () => {
    const id = ++requestId.current;
    const task = usePythonComponentTask.getState();
    if (pythonComponentTaskBusy(task.phase) && (task.id === "rag" || task.phase !== "installing")) {
      setAvailability("checking");
      return;
    }
    try {
      const items = await getPythonComponents();
      if (id === requestId.current) {
        reconcileRAGActivation(items);
        const task = usePythonComponentTask.getState();
        if (task.verification && (task.phase === "error" || task.phase === "unconfirmed")) {
          setAvailability(task.phase === "error" ? "missing" : "error");
        } else {
          setAvailability(items.some(item => item.id === "rag" && !item.active) ? "missing" : "ready");
        }
      }
    } catch {
      if (id === requestId.current) {
        setAvailability(isLocalLikeRuntimeMode(getRuntimeMode()) ? "error" : "ready");
      }
    }
  }, []);
  useEffect(() => {
    if (verification && verification !== lastVerification.current) {
      setAvailability(phase === "unconfirmed" ? "error" : phase === "error" ? "missing" : "ready");
    } else {
      void refresh();
    }
    lastVerification.current = verification;
    window.addEventListener("focus", refresh);
    window.addEventListener(PYTHON_COMPONENTS_CHANGED_EVENT, refresh);
    return () => {
      ++requestId.current;
      window.removeEventListener("focus", refresh);
      window.removeEventListener(PYTHON_COMPONENTS_CHANGED_EVENT, refresh);
    };
  }, [refresh, pathname, phase, verification]);
  return <RAGComponentContext.Provider value={{ availability, refresh }}>{children}</RAGComponentContext.Provider>;
}

export function useRAGComponent() {
  return useContext(RAGComponentContext);
}
