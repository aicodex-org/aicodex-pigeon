//go:build darwin && cgo && !nogui

#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>

extern int pigeonAICodexBrokerWantsCallback(char *id, char *url);
extern void pigeonAICodexBrokerFinished(char *id, char *url);

@interface PigeonAICodexBrokerWindow : NSObject <NSWindowDelegate, WKNavigationDelegate, WKUIDelegate>
@property(nonatomic, copy) NSString *attempt;
@property(nonatomic, retain) NSWindow *window;
@property(nonatomic, retain) WKWebView *webView;
@property(nonatomic) BOOL finished;
- (void)finishWithURL:(NSURL *)url;
@end

// These windows never use Wails' WebView or message handlers. The remote page
// has a separate, ephemeral cookie store and no bridge to the application.
static NSMutableDictionary<NSString *, PigeonAICodexBrokerWindow *> *brokerWindows;

static BOOL brokerAllowsHTTPS(NSURL *url) {
    return [url.scheme.lowercaseString isEqualToString:@"https"] && url.host.length > 0 &&
           url.user == nil && url.password == nil;
}

@implementation PigeonAICodexBrokerWindow

- (void)dealloc {
    [_webView release];
    [_window release];
    [_attempt release];
    [super dealloc];
}

- (void)windowWillClose:(NSNotification *)note {
    [self retain];
    BOOL cancelled = !self.finished;
    self.finished = YES;
    self.webView.navigationDelegate = nil;
    self.webView.UIDelegate = nil;
    [self.webView stopLoading];
    [brokerWindows removeObjectForKey:self.attempt];
    if (cancelled) {
        pigeonAICodexBrokerFinished((char *)self.attempt.UTF8String, NULL);
    }
    [self release];
}

- (void)finishWithURL:(NSURL *)url {
    if (self.finished) return;
    [self retain];
    NSString *callback = [url.absoluteString copy];
    self.finished = YES;
    [self.window close];
    if (callback != nil) {
        pigeonAICodexBrokerFinished((char *)self.attempt.UTF8String, (char *)callback.UTF8String);
    }
    [callback release];
    [self release];
}

- (void)webView:(WKWebView *)webView decidePolicyForNavigationAction:(WKNavigationAction *)action
decisionHandler:(void (^)(WKNavigationActionPolicy))decisionHandler {
    NSURL *url = action.request.URL;
    if (self.finished || action.targetFrame == nil) {
        decisionHandler(WKNavigationActionPolicyCancel);
        return;
    }
    if (action.targetFrame.isMainFrame && brokerAllowsHTTPS(url) &&
        pigeonAICodexBrokerWantsCallback((char *)self.attempt.UTF8String, (char *)url.absoluteString.UTF8String)) {
        decisionHandler(WKNavigationActionPolicyCancel);
        [self finishWithURL:url];
        return;
    }
    // Blank subframes are allowed, including iframe bootstrap documents. The
    // main frame stays HTTPS-only and new top-level windows are not created.
    BOOL allowed = brokerAllowsHTTPS(url) ||
        (!action.targetFrame.isMainFrame && [url.absoluteString isEqualToString:@"about:blank"]);
    decisionHandler(allowed ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}

- (void)webView:(WKWebView *)webView decidePolicyForNavigationResponse:(WKNavigationResponse *)response
decisionHandler:(void (^)(WKNavigationResponsePolicy))decisionHandler {
    NSURL *url = response.response.URL;
    if (self.finished || (response.isForMainFrame && !brokerAllowsHTTPS(url))) {
        decisionHandler(WKNavigationResponsePolicyCancel);
        return;
    }
    if (response.isForMainFrame &&
        pigeonAICodexBrokerWantsCallback((char *)self.attempt.UTF8String, (char *)url.absoluteString.UTF8String)) {
        decisionHandler(WKNavigationResponsePolicyCancel);
        [self finishWithURL:url];
        return;
    }
    decisionHandler(response.canShowMIMEType ? WKNavigationResponsePolicyAllow : WKNavigationResponsePolicyCancel);
}

- (void)webView:(WKWebView *)webView requestMediaCapturePermissionForOrigin:(WKSecurityOrigin *)origin
 initiatedByFrame:(WKFrameInfo *)frame type:(WKMediaCaptureType)type
  decisionHandler:(void (^)(WKPermissionDecision))decisionHandler API_AVAILABLE(macos(12.0)) {
    decisionHandler(WKPermissionDecisionDeny);
}

@end

int pigeonOpenAICodexBrokerWindow(const char *id, const char *startURL) {
    @autoreleasepool {
        NSString *attempt = [NSString stringWithUTF8String:id];
        NSURL *url = [NSURL URLWithString:[NSString stringWithUTF8String:startURL]];
        if (attempt.length == 0 || !brokerAllowsHTTPS(url) || brokerWindows[attempt] != nil) return 0;
        if (brokerWindows == nil) brokerWindows = [[NSMutableDictionary alloc] init];

        PigeonAICodexBrokerWindow *broker = [[PigeonAICodexBrokerWindow alloc] init];
        broker.attempt = attempt;
        WKWebViewConfiguration *configuration = [[WKWebViewConfiguration alloc] init];
        configuration.websiteDataStore = [WKWebsiteDataStore nonPersistentDataStore];
        NSRect frame = NSMakeRect(0, 0, 880, 740);
        WKWebView *webView = [[WKWebView alloc] initWithFrame:frame configuration:configuration];
        [configuration release];
        broker.webView = webView;
        [webView release];
        broker.webView.navigationDelegate = broker;
        broker.webView.UIDelegate = broker;
        broker.webView.allowsLinkPreview = NO;

        NSWindow *window = [[NSWindow alloc] initWithContentRect:frame
            styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskResizable
            backing:NSBackingStoreBuffered defer:NO];
        broker.window = window;
        [window release];
        broker.window.releasedWhenClosed = NO;
        broker.window.delegate = broker;
        broker.window.contentView = broker.webView;
        broker.window.title = @"AICodex Gateway";
        broker.window.minSize = NSMakeSize(480, 500);
        brokerWindows[attempt] = broker;
        [broker.window center];
        [broker.window makeKeyAndOrderFront:nil];
        if (@available(macOS 14.0, *)) {
            [NSApp activate];
        } else {
            [NSApp activateIgnoringOtherApps:YES];
        }
        [broker.webView loadRequest:[NSURLRequest requestWithURL:url]];
        [broker release];
        return 1;
    }
}

void pigeonCloseAICodexBrokerWindow(const char *id) {
    @autoreleasepool {
        [brokerWindows[[NSString stringWithUTF8String:id]] finishWithURL:nil];
    }
}
