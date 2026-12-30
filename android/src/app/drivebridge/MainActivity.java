package app.drivebridge;

import android.Manifest;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.ActivityInfo;
import android.content.pm.PackageManager;
import android.graphics.Color;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;
import android.view.Gravity;
import android.view.HapticFeedbackConstants;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowManager;
import android.webkit.JavascriptInterface;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.io.File;
import java.lang.ref.WeakReference;

public class MainActivity extends Activity {
    private static WeakReference<MainActivity> open = new WeakReference<>(null);

    private final Handler main = new Handler(Looper.getMainLooper());
    private FrameLayout frame;
    private WebView web;
    private View fullscreen;
    private WebChromeClient.CustomViewCallback fullscreenDone;
    private String loaded;
    private boolean askedNotify;

    static void closeAll() {
        MainActivity a = open.get();
        if (a != null) a.finishAndRemoveTask();
    }

    @Override protected void onCreate(Bundle b) {
        super.onCreate(b);
        open = new WeakReference<>(this);
        frame = new FrameLayout(this);
        setContentView(frame);
    }

    @Override protected void onResume() {
        super.onResume();
        if (!hasStorage()) { showPermission(); return; }
        if (Build.VERSION.SDK_INT >= 33 && !askedNotify
                && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            askedNotify = true;
            requestPermissions(new String[] {Manifest.permission.POST_NOTIFICATIONS}, 2);
        }
        if (CoreService.url == null) {
            CoreService.error = null;
            startForegroundService(new Intent(this, CoreService.class));
        }
        waitForCore();
    }

    @Override protected void onPause() {
        main.removeCallbacks(poll);
        super.onPause();
    }

    private boolean hasStorage() {
        if (Build.VERSION.SDK_INT >= 30) return Environment.isExternalStorageManager();
        return checkSelfPermission(Manifest.permission.WRITE_EXTERNAL_STORAGE) == PackageManager.PERMISSION_GRANTED;
    }

    private void askStorage() {
        if (Build.VERSION.SDK_INT < 30) {
            if (askedOnce && !shouldShowRequestPermissionRationale(Manifest.permission.WRITE_EXTERNAL_STORAGE)) {
                startActivity(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:" + getPackageName())));
                return;
            }
            askedOnce = true;
            requestPermissions(new String[] {Manifest.permission.READ_EXTERNAL_STORAGE, Manifest.permission.WRITE_EXTERNAL_STORAGE}, 1);
            return;
        }
        try {
            startActivity(new Intent(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION, Uri.parse("package:" + getPackageName())));
        } catch (ActivityNotFoundException e) {
            startActivity(new Intent(Settings.ACTION_MANAGE_ALL_FILES_ACCESS_PERMISSION));
        }
    }
    private boolean askedOnce;

    private void showPermission() {
        message("Allow access to your files",
                "DriveBridge shows this phone's folders on your PC, and moves or deletes files when you ask. Android needs your permission for that.\n\nOnly a device you have paired can reach them, and only while DriveBridge is on.",
                "Allow access", new View.OnClickListener() {
                    @Override public void onClick(View v) { askStorage(); }
                });
    }

    private void message(String title, String text, String button, View.OnClickListener action) {
        dropWeb();
        float d = getResources().getDisplayMetrics().density;
        LinearLayout l = new LinearLayout(this);
        l.setOrientation(LinearLayout.VERTICAL);
        l.setGravity(Gravity.CENTER_VERTICAL);
        l.setPadding((int) (28 * d), 0, (int) (28 * d), 0);
        TextView t = new TextView(this);
        t.setText(title);
        t.setTextSize(24);
        l.addView(t);
        TextView x = new TextView(this);
        x.setText(text);
        x.setTextSize(16);
        x.setPadding(0, (int) (12 * d), 0, (int) (24 * d));
        l.addView(x);
        if (button != null) {
            Button b = new Button(this);
            b.setText(button);
            b.setOnClickListener(action);
            l.addView(b, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, (int) (52 * d)));
        }
        frame.removeAllViews();
        frame.addView(l);
    }

    private final Runnable poll = new Runnable() {
        @Override public void run() { waitForCore(); }
    };

    private void waitForCore() {
        main.removeCallbacks(poll);
        if (CoreService.error != null) {
            message("DriveBridge stopped", CoreService.error, "Try again", new View.OnClickListener() {
                @Override public void onClick(View v) {
                    CoreService.error = null;
                    startForegroundService(new Intent(MainActivity.this, CoreService.class));
                    waitForCore();
                }
            });
            return;
        }
        String url = CoreService.url;
        if (url != null && !url.equals(loaded)) showWeb(url);
        else if (url == null && web == null) message("Starting…", "", null, null);
        main.postDelayed(poll, url == null ? 150 : 2000);
    }

    private void dropWeb() {
        if (web == null) return;
        hideFullscreen();
        frame.removeAllViews();
        web.destroy();
        web = null;
        loaded = null;
        getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        setRequestedOrientation(ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED);
    }

    private void showWeb(String url) {
        dropWeb();
        final Uri home = Uri.parse(url);
        web = new WebView(this);
        web.setBackgroundColor(Color.TRANSPARENT);
        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setMediaPlaybackRequiresUserGesture(false);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        web.addJavascriptInterface(new Bridge(), "Android");
        web.setWebViewClient(new WebViewClient() {
            @Override public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
                return !home.getAuthority().equals(r.getUrl().getAuthority());
            }
        });
        web.setWebChromeClient(new WebChromeClient() {
            @Override public void onShowCustomView(View v, CustomViewCallback done) {
                hideFullscreen();
                fullscreen = v;
                fullscreenDone = done;
                v.setBackgroundColor(Color.BLACK);
                frame.addView(v);
                getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_FULLSCREEN
                        | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY);
            }
            @Override public void onHideCustomView() { hideFullscreen(); }
        });
        frame.removeAllViews();
        frame.addView(web);
        web.loadUrl(url);
        loaded = url;
    }

    private void hideFullscreen() {
        if (fullscreen == null) return;
        frame.removeView(fullscreen);
        fullscreen = null;
        getWindow().getDecorView().setSystemUiVisibility(0);
        WebChromeClient.CustomViewCallback done = fullscreenDone;
        fullscreenDone = null;
        done.onCustomViewHidden();
    }

    @Override public void onBackPressed() {
        if (fullscreen != null) { hideFullscreen(); return; }
        if (web == null) { finish(); return; }
        web.evaluateJavascript("window.goBack ? goBack() : false", new ValueCallback<String>() {
            @Override public void onReceiveValue(String v) {
                if (!"true".equals(v)) moveTaskToBack(true);
            }
        });
    }

    @Override public void onRequestPermissionsResult(int code, String[] p, int[] r) { /* onResume runs next */ }

    @Override protected void onDestroy() {
        main.removeCallbacks(poll);
        dropWeb();
        super.onDestroy();
    }

    class Bridge {
        /** While the PC's screen is shown: stay awake, and turn with the phone even if rotation is locked. */
        @JavascriptInterface public void control(final boolean on) {
            main.post(new Runnable() {
                @Override public void run() {
                    if (on) getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
                    else getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
                    setRequestedOrientation(on ? ActivityInfo.SCREEN_ORIENTATION_FULL_SENSOR : ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED);
                }
            });
        }

        /** Whether the gesture help was shown before; it is needed only once. */
        @JavascriptInterface public boolean helpSeen() {
            android.content.SharedPreferences p = getPreferences(MODE_PRIVATE);
            boolean seen = p.getBoolean("helpSeen", false);
            p.edit().putBoolean("helpSeen", true).apply();
            return seen;
        }

        /** Opens the Tailscale sign-in page in the browser, and nothing else. */
        @JavascriptInterface public void signIn(String url) {
            Uri u = Uri.parse(url);
            if (!"https".equals(u.getScheme()) || !"login.tailscale.com".equals(u.getHost())) return;
            try { startActivity(new Intent(Intent.ACTION_VIEW, u)); } catch (ActivityNotFoundException ignored) { }
        }

        /** The small bump that confirms a long press. */
        @JavascriptInterface public void bump() {
            main.post(new Runnable() {
                @Override public void run() { if (web != null) web.performHapticFeedback(HapticFeedbackConstants.LONG_PRESS); }
            });
        }

        /** Opens a file in another app. Returns a message if that is not possible. */
        @JavascriptInterface public String open(String path) {
            File f = new File(path);
            Uri u = OpenProvider.share(f);
            Intent i = new Intent(Intent.ACTION_VIEW).setDataAndType(u, OpenProvider.type(f.getName()))
                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
            try {
                startActivity(Intent.createChooser(i, "Open with"));
                return "";
            } catch (RuntimeException e) {
                return "No app on this phone can open that type of file.";
            }
        }
    }
}
