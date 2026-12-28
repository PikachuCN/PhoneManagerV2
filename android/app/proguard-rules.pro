# PhoneManager Agent v2 R8 / ProGuard rules

# Preserve Android entry points referenced via Manifest / reflection
-keep public class com.mcms.phonemanager.agent.AgentApp
-keep public class com.mcms.phonemanager.agent.ui.MainActivity
-keep public class com.mcms.phonemanager.agent.core.CoreManageService
-keep public class com.mcms.phonemanager.agent.core.KeepAliveJobService
-keep public class com.mcms.phonemanager.agent.core.BootReceiver
-keep public class com.mcms.phonemanager.agent.core.WakeupAlarmReceiver
-keep public class com.mcms.phonemanager.agent.core.ProvisioningProvider
-keep public class com.mcms.phonemanager.agent.core.ProvisioningReceiver
-keep public class com.mcms.phonemanager.agent.core.OtaApkContentProvider
-keep public class com.mcms.phonemanager.agent.core.OtaInstallResultReceiver
-keep public class com.mcms.phonemanager.agent.core.PackageEventReceiver
-keep public class com.mcms.phonemanager.agent.accessibility.AgentAccessibilityService
-keep public class com.mcms.phonemanager.agent.ime.AgentInputMethodService
-keep public class com.mcms.phonemanager.agent.enterprise.EnterpriseAdminReceiver
-keep public class com.mcms.phonemanager.agent.projection.ProjectionConsentActivity
-keep public class com.mcms.phonemanager.agent.projection.ScreenProjectionService

# OkHttp3 & Okio standard keep rules
-dontwarn okhttp3.**
-dontwarn okio.**
-dontwarn javax.annotation.**
-dontwarn org.conscrypt.**
-dontwarn org.bouncycastle.**
-dontwarn org.openjsse.**

-keepnames class okhttp3.internal.publicsuffix.PublicSuffixDatabase

# Coroutines
-keepnames class kotlinx.coroutines.internal.MainDispatcherFactory {}
-keepnames class kotlinx.coroutines.CoroutineExceptionHandler {}
-dontwarn kotlinx.coroutines.**

# Strip verbose debug logs in release if needed, keep stack line numbers for crash diagnostics
-keepattributes SourceFile,LineNumberTable
