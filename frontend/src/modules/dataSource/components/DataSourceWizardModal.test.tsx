import { Form } from "antd";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { isDesktopRuntime } from "@/runtime/mode";
import DataSourceWizardModal from "./DataSourceWizardModal";

vi.mock("@/runtime/mode", async (load) => ({ ...await load<object>(), isDesktopRuntime: vi.fn() }));

function LocalSourceWizard({ onChooseFolder }: { onChooseFolder?: () => void }) {
  const [form] = Form.useForm();
  return (
    <DataSourceWizardModal
      t={(key: string) => key}
      wizardMode="create" wizardOpen wizardStep={1} form={form}
      selectedType="local" allowTypeSelection={false} syncMode="manual"
      saving={false} isFeishuSetupReady={false}
      localDiscoveryAccess={onChooseFolder && {
        available: true, discoveryConsentGranted: false, discoveryRoots: [], allowedRoots: [],
      }}
      onChooseLocalDiscoveryLocations={onChooseFolder}
      onClose={vi.fn()} onPrev={vi.fn()} onNext={vi.fn()} onSave={vi.fn()}
      onSelectType={vi.fn()} onResetFeishuSetup={vi.fn()}
    />
  );
}

afterEach(cleanup);

it("shows path selection without prompting for folder import in web runtimes", () => {
  vi.mocked(isDesktopRuntime).mockReturnValue(false);
  render(<LocalSourceWizard />);
  expect(screen.getByRole("combobox", { name: "admin.dataSourceAccessPath" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /admin\.importLocalFolder$/ })).not.toBeInTheDocument();
  expect(screen.queryByText("admin.importLocalFolderHint")).not.toBeInTheDocument();
});

it("opens the folder chooser from an empty desktop wizard", () => {
  vi.mocked(isDesktopRuntime).mockReturnValue(true);
  const chooseFolder = vi.fn();
  render(<LocalSourceWizard onChooseFolder={chooseFolder} />);
  fireEvent.click(screen.getByRole("button", { name: /admin\.importLocalFolder$/ }));
  expect(chooseFolder).toHaveBeenCalledOnce();
});
