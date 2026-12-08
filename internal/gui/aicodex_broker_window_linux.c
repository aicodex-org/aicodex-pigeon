//go:build linux && !android && cgo && !nogui

#include <gtk/gtk.h>
#if GTK_MAJOR_VERSION == 4
#include <webkit/webkit.h>
#else
#include <webkit2/webkit2.h>
#endif
#include "aicodex_broker_window_linux.h"

extern int pigeonLinuxBrokerNavigation(char *id, char *uri, int frame);
extern void pigeonLinuxBrokerFinished(char *id, char *uri);

struct PigeonLinuxBrokerWindow {
    char *id;
    GtkWindow *window;
    WebKitWebView *view;
    gboolean closing;
};

static void free_broker(gpointer data) {
    PigeonLinuxBrokerWindow *broker = data;
    g_free(broker->id);
    g_free(broker);
}

static gboolean destroy_window(gpointer data) {
#if GTK_MAJOR_VERSION == 4
    gtk_window_destroy(GTK_WINDOW(data));
#else
    gtk_widget_destroy(GTK_WIDGET(data));
#endif
    return G_SOURCE_REMOVE;
}

static void finish(PigeonLinuxBrokerWindow *broker, const char *uri) {
    if (broker->closing) return;
    broker->closing = TRUE;
    pigeonLinuxBrokerFinished(broker->id, (char *)uri);
    // WebKit can retain the view after the window frees the broker.
    g_signal_handlers_disconnect_by_data(broker->view, broker);
    webkit_web_view_stop_loading(broker->view);
    // Let WebKit release the policy decision before destroying its view.
    g_idle_add_full(G_PRIORITY_DEFAULT_IDLE, destroy_window, g_object_ref(broker->window), g_object_unref);
}

#if GTK_MAJOR_VERSION == 4
static gboolean close_window(GtkWindow *window, PigeonLinuxBrokerWindow *broker) {
#else
static gboolean close_window(GtkWidget *window, GdkEvent *event, PigeonLinuxBrokerWindow *broker) {
#endif
    finish(broker, NULL);
    return TRUE;
}

static void load_changed(WebKitWebView *view, WebKitLoadEvent event, PigeonLinuxBrokerWindow *broker) {
    if (broker->closing || (event != WEBKIT_LOAD_STARTED && event != WEBKIT_LOAD_REDIRECTED)) return;
    const char *uri = webkit_web_view_get_uri(view);
    if (uri && pigeonLinuxBrokerNavigation(broker->id, (char *)uri, PIGEON_BROKER_MAIN_FRAME) == PIGEON_BROKER_COMPLETE)
        finish(broker, uri);
}

static gboolean decide_policy(WebKitWebView *view, WebKitPolicyDecision *decision,
                              WebKitPolicyDecisionType type, PigeonLinuxBrokerWindow *broker) {
    int result = PIGEON_BROKER_BLOCK;
    const char *uri = NULL;
    if (!broker->closing && type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION) {
        WebKitNavigationAction *action = webkit_navigation_policy_decision_get_navigation_action(WEBKIT_NAVIGATION_POLICY_DECISION(decision));
        uri = webkit_uri_request_get_uri(webkit_navigation_action_get_request(action));
        result = pigeonLinuxBrokerNavigation(broker->id, (char *)uri, PIGEON_BROKER_UNKNOWN_FRAME);
    } else if (!broker->closing && type == WEBKIT_POLICY_DECISION_TYPE_RESPONSE) {
        WebKitResponsePolicyDecision *response = WEBKIT_RESPONSE_POLICY_DECISION(decision);
        uri = webkit_uri_request_get_uri(webkit_response_policy_decision_get_request(response));
        int frame = webkit_response_policy_decision_is_main_frame_main_resource(response) ? PIGEON_BROKER_MAIN_FRAME : PIGEON_BROKER_SUBFRAME;
        result = pigeonLinuxBrokerNavigation(broker->id, (char *)uri, frame);
        if (result == PIGEON_BROKER_ALLOW && !webkit_response_policy_decision_is_mime_type_supported(response))
            result = PIGEON_BROKER_BLOCK;
    }
    if (result == PIGEON_BROKER_ALLOW) return FALSE;
    // Keep the URI alive across ignore(), which can invalidate the request.
    char *callback = result == PIGEON_BROKER_COMPLETE ? g_strdup(uri) : NULL;
    webkit_policy_decision_ignore(decision);
    if (callback) {
        finish(broker, callback);
        g_free(callback);
    }
    return TRUE;
}

static gboolean deny_permission(WebKitWebView *view, WebKitPermissionRequest *request, gpointer data) {
    webkit_permission_request_deny(request);
    return TRUE;
}

static void cancel_download(GObject *session, WebKitDownload *download, gpointer data) {
    webkit_download_cancel(download);
}

PigeonLinuxBrokerWindow *pigeonLinuxBrokerCreate(void *owner, const char *id) {
#if GTK_MAJOR_VERSION == 4
    // URI schemes belong to the web context. Wails registers its local
    // asset and API scheme on the default context.
    WebKitWebContext *context = webkit_web_context_new();
    WebKitNetworkSession *session = webkit_network_session_new_ephemeral();
    g_signal_connect(session, "download-started", G_CALLBACK(cancel_download), NULL);
    WebKitWebView *view = g_object_new(WEBKIT_TYPE_WEB_VIEW,
                                      "web-context", context,
                                      "network-session", session, NULL);
    g_object_unref(context);
    g_object_unref(session);
    GtkWindow *window = GTK_WINDOW(gtk_window_new());
    gtk_window_set_child(window, GTK_WIDGET(view));
#else
    WebKitWebContext *context = webkit_web_context_new_ephemeral();
    g_signal_connect(context, "download-started", G_CALLBACK(cancel_download), NULL);
    WebKitWebView *view = WEBKIT_WEB_VIEW(webkit_web_view_new_with_context(context));
    g_object_unref(context);
    GtkWindow *window = GTK_WINDOW(gtk_window_new(GTK_WINDOW_TOPLEVEL));
    gtk_container_add(GTK_CONTAINER(window), GTK_WIDGET(view));
#endif
    gtk_window_set_title(window, "AICodex Gateway");
    gtk_window_set_default_size(window, 880, 740);
    if (owner) gtk_window_set_transient_for(window, GTK_WINDOW(owner));

    PigeonLinuxBrokerWindow *broker = g_new0(PigeonLinuxBrokerWindow, 1);
    broker->id = g_strdup(id);
    broker->window = window;
    broker->view = view;
    g_object_set_data_full(G_OBJECT(window), "pigeon-aicodex-broker", broker, free_broker);
#if GTK_MAJOR_VERSION == 4
    g_signal_connect(window, "close-request", G_CALLBACK(close_window), broker);
#else
    g_signal_connect(window, "delete-event", G_CALLBACK(close_window), broker);
#endif
    g_signal_connect(view, "decide-policy", G_CALLBACK(decide_policy), broker);
    g_signal_connect(view, "load-changed", G_CALLBACK(load_changed), broker);
    g_signal_connect(view, "permission-request", G_CALLBACK(deny_permission), NULL);
    return broker;
}

void pigeonLinuxBrokerShow(PigeonLinuxBrokerWindow *broker, const char *start) {
#if GTK_MAJOR_VERSION == 3
    gtk_widget_show_all(GTK_WIDGET(broker->window));
#endif
    gtk_window_present(broker->window);
    webkit_web_view_load_uri(broker->view, start);
}

void pigeonLinuxBrokerClose(PigeonLinuxBrokerWindow *broker) {
    finish(broker, NULL);
}
