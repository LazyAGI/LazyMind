import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { Button } from "antd";
import { AUTH_USER_CHANGE_EVENT } from "@/components/auth";
import { getProfileMemory, USER_PROFILE_CHANGED_EVENT } from "@/modules/memory/currentMemoryApi";
import { hasConfiguredProfile } from "@/modules/memory/currentMemoryViewModel";
import {
  USER_UI_PREFERENCES_CHANGED_EVENT,
  fetchUserUiPreferences,
  patchUserUiPreferences,
} from "@/modules/user/uiPreferencesApi";

interface Props {
  /** 如果为 true，则配置服务尚不可用，暂不渲染 */
  hidden?: boolean;
}

const PreferenceConfigNotice = ({ hidden }: Props) => {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [visible, setVisible] = useState(false);

  useEffect(() => {
    setVisible(false);
    if (hidden) return;

    let generation = 0;
    let retryTimer: number | undefined;
    const loadPreferences = async () => {
      const request = ++generation;
      window.clearTimeout(retryTimer);
      try {
        const prefs = await fetchUserUiPreferences({ silentError: true } as never);
        if (request !== generation) return;
        // Older desktop Core versions expose the profile only through the memory endpoint.
        const shouldShow = !prefs.chat_preference_notice_dismissed &&
          !(prefs.user_profile_configured ?? hasConfiguredProfile(await getProfileMemory({ silentError: true })));
        if (request === generation) setVisible(shouldShow);
      } catch {
        if (request !== generation) return;
        setVisible(false);
        retryTimer = window.setTimeout(loadPreferences, 1000);
      }
    };
    const userChanged = () => {
      setVisible(false);
      void loadPreferences();
    };
    void loadPreferences();
    window.addEventListener("focus", loadPreferences);
    window.addEventListener(AUTH_USER_CHANGE_EVENT, userChanged);
    window.addEventListener(USER_PROFILE_CHANGED_EVENT, loadPreferences);
    window.addEventListener(USER_UI_PREFERENCES_CHANGED_EVENT, loadPreferences);
    return () => {
      generation++;
      window.clearTimeout(retryTimer);
      window.removeEventListener("focus", loadPreferences);
      window.removeEventListener(AUTH_USER_CHANGE_EVENT, userChanged);
      window.removeEventListener(USER_PROFILE_CHANGED_EVENT, loadPreferences);
      window.removeEventListener(USER_UI_PREFERENCES_CHANGED_EVENT, loadPreferences);
    };
  }, [hidden]);

  if (hidden || !visible) return null;

  const handleDismiss = () => {
    setVisible(false);
    patchUserUiPreferences({ chat_preference_notice_dismissed: true }).catch(
      (error) => {
        console.error("Failed to persist preference notice dismissal:", error);
      },
    );
  };

  return (
    <div
      className="model-provider-warning-banner preference-config-notice"
      role="alert"
    >
      <span className="model-provider-warning-text">
        {t("chat.preferenceNotConfigured")}
      </span>
      <Button
        type="primary"
        size="small"
        className="model-provider-warning-action"
        onClick={() => navigate("/memory-management/experience")}
      >
        {t("chat.goToConfigure")}
      </Button>
      <Button
        type="link"
        size="small"
        className="preference-config-dismiss"
        onClick={handleDismiss}
      >
        {t("chat.dontShowAgain")}
      </Button>
    </div>
  );
};

export default PreferenceConfigNotice;
