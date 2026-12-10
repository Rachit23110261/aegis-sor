#ifdef _WIN32
  #ifndef WIN32_LEAN_AND_MEAN
    #define WIN32_LEAN_AND_MEAN
  #endif
  #include <winsock2.h>
  #include <ws2tcpip.h>
  #include <mswsock.h>
  #pragma comment(lib, "ws2_32.lib")
  using socket_t = SOCKET;
  constexpr socket_t kInvalidSocket = INVALID_SOCKET;
  inline void close_socket(socket_t s) { closesocket(s); }
#else
  #include <arpa/inet.h>
  #include <netinet/in.h>
  #include <sys/select.h>
  #include <sys/socket.h>
  #include <sys/time.h>
  #include <unistd.h>
  using socket_t = int;
  constexpr socket_t kInvalidSocket = -1;
  inline void close_socket(socket_t s) { close(s); }
#endif

#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <functional>
#include <iostream>
#include <list>
#include <map>
#include <memory>
#include <unordered_map>

constexpr uint8_t MSG_NEW_ORDER       = 0;
constexpr uint8_t MSG_CANCEL_ORDER    = 1;
constexpr uint8_t MSG_INIT_SESSION    = 2;
constexpr uint8_t MSG_DESTROY_SESSION = 3;
constexpr uint8_t MSG_TICK_BARRIER    = 4;

constexpr uint8_t SIDE_BID = 0;
constexpr uint8_t SIDE_ASK = 1;

constexpr uint8_t ORDER_LIMIT = 0;
constexpr uint8_t ORDER_IOC   = 1;

constexpr uint8_t MSG_INCREMENTAL = 0;
constexpr uint8_t MSG_SNAPSHOT    = 1;
constexpr uint8_t MSG_HEARTBEAT   = 2;

constexpr uint8_t ACTION_ADD    = 0;
constexpr uint8_t ACTION_UPDATE = 1;
constexpr uint8_t ACTION_DELETE = 2;

constexpr uint8_t EXEC_NEW      = 0;
constexpr uint8_t EXEC_PARTIAL  = 1;
constexpr uint8_t EXEC_FILLED   = 2;
constexpr uint8_t EXEC_CANCELED = 3;
constexpr uint8_t EXEC_REJECTED = 4;
constexpr uint8_t EXEC_TICK_ACK = 5;

constexpr int64_t kSessionIdleTimeoutNs = 60'000'000'000LL; // 60 seconds

#pragma pack(push, 1)
struct OrderMsg {
    uint64_t session_id;
    uint8_t  msg_type;
    uint8_t  venue_id;
    uint8_t  side;
    uint8_t  order_type;
    uint32_t broker_id;
    uint64_t order_id;
    int64_t  price;
    uint64_t qty;
};

struct Tick {
    uint64_t session_id;
    uint8_t  venue_id;
    uint8_t  side;
    uint8_t  msg_type;
    uint8_t  action;
    uint8_t  pad[4];
    uint64_t seq_num;
    int64_t  price;
    uint64_t qty;
    uint32_t timestamp_ns;
};

struct ExecReport {
    uint64_t session_id;
    uint8_t  venue_id;
    uint8_t  status;
    uint8_t  side;
    uint8_t  pad;
    uint32_t broker_id;
    uint64_t order_id;
    int64_t  last_price;
    uint64_t last_qty;
};
#pragma pack(pop)

static_assert(sizeof(OrderMsg) == 40, "OrderMsg must be 40 bytes");
static_assert(sizeof(Tick) == 44, "Tick must be 44 bytes");
static_assert(sizeof(ExecReport) == 40, "ExecReport must be 40 bytes");

inline uint32_t now_ns32() {
    auto now = std::chrono::steady_clock::now().time_since_epoch();
    return static_cast<uint32_t>(
        std::chrono::duration_cast<std::chrono::nanoseconds>(now).count());
}

inline int64_t now_ns() {
    auto now = std::chrono::steady_clock::now().time_since_epoch();
    return std::chrono::duration_cast<std::chrono::nanoseconds>(now).count();
}

struct RestingOrder {
    uint64_t order_id;
    uint32_t broker_id;
    int64_t  price;
    uint64_t qty;
    uint8_t  side;
};

struct PriceLevel {
    uint64_t total_qty = 0;
    std::list<RestingOrder> orders; // std::list keeps iterators valid for O(1) cancel
};

struct OrderLocator {
    uint8_t side;
    int64_t price;
    std::list<RestingOrder>::iterator it;
};

class SessionPublisher {
public:
    SessionPublisher(socket_t sock, uint8_t venue_id, uint64_t session_id,
                     const sockaddr_in& client_ip, uint16_t tick_port, uint16_t exec_port)
        : sock_(sock), venue_id_(venue_id), session_id_(session_id), tick_seq_(0), exec_seq_(0) {
        tick_addr_ = client_ip;
        tick_addr_.sin_port = htons(tick_port);

        exec_addr_ = client_ip;
        exec_addr_.sin_port = htons(exec_port);
    }

    void publish_tick(uint8_t side, uint8_t action, int64_t price, uint64_t qty,
                      uint8_t msg_type = MSG_INCREMENTAL) {
        Tick t{};
        t.session_id   = session_id_;
        t.venue_id     = venue_id_;
        t.side         = side;
        t.msg_type     = msg_type;
        t.action       = action;
        t.seq_num      = ++tick_seq_;
        t.price        = price;
        t.qty          = qty;
        t.timestamp_ns = now_ns32();

        sendto(sock_, reinterpret_cast<const char*>(&t), sizeof(Tick), 0,
               reinterpret_cast<const sockaddr*>(&tick_addr_), sizeof(tick_addr_));
    }

    void publish_heartbeat() {
        publish_tick(SIDE_BID, ACTION_UPDATE, 0, 0, MSG_HEARTBEAT);
    }

    void publish_exec(uint8_t status, uint8_t side, uint32_t broker_id,
                      uint64_t order_id, int64_t last_price, uint64_t last_qty) {
        ++exec_seq_;

        ExecReport er{};
        er.session_id = session_id_;
        er.venue_id   = venue_id_;
        er.status     = status;
        er.side       = side;
        er.broker_id  = broker_id;
        er.order_id   = order_id;
        er.last_price = last_price;
        er.last_qty   = last_qty;

        sendto(sock_, reinterpret_cast<const char*>(&er), sizeof(ExecReport), 0,
               reinterpret_cast<const sockaddr*>(&exec_addr_), sizeof(exec_addr_));
    }

    // Sends lock-step tick barrier confirmation carrying exact session sequence watermarks
    // for both Tick (last_qty) and ExecReport (last_price) UDP channels.
    void publish_tick_ack(uint64_t tick_num) {
        ExecReport ack{};
        ack.session_id = session_id_;
        ack.venue_id   = venue_id_;
        ack.status     = EXEC_TICK_ACK;
        ack.side       = SIDE_BID;
        ack.broker_id  = 0;
        ack.order_id   = tick_num;
        ack.last_price = static_cast<int64_t>(exec_seq_);
        ack.last_qty   = tick_seq_;

        sendto(sock_, reinterpret_cast<const char*>(&ack), sizeof(ExecReport), 0,
               reinterpret_cast<const sockaddr*>(&exec_addr_), sizeof(exec_addr_));
    }

private:
    socket_t    sock_;
    uint8_t     venue_id_;
    uint64_t    session_id_;
    uint64_t    tick_seq_;
    uint64_t    exec_seq_;
    sockaddr_in tick_addr_{};
    sockaddr_in exec_addr_{};
};

class MatchingEngine {
public:
    explicit MatchingEngine(std::unique_ptr<SessionPublisher> pub)
        : pub_(std::move(pub)), last_activity_ns_(now_ns()), orders_processed_(0) {}

    int64_t  last_activity_ns() const { return last_activity_ns_; }
    uint64_t orders_processed() const { return orders_processed_; }

    void process(const OrderMsg& msg, int64_t ts_ns) {
        last_activity_ns_ = ts_ns;

        if (msg.msg_type == MSG_CANCEL_ORDER) {
            ++orders_processed_;
            cancel_order(msg.broker_id, msg.order_id);
            return;
        }
        if (msg.msg_type != MSG_NEW_ORDER) {
            pub_->publish_exec(EXEC_REJECTED, msg.side, msg.broker_id, msg.order_id, msg.price, 0);
            return;
        }

        ++orders_processed_;
        if (msg.qty == 0 ||
            msg.price <= 0 ||
            msg.side > SIDE_ASK ||
            msg.order_type > ORDER_IOC) {
            pub_->publish_exec(EXEC_REJECTED, msg.side, msg.broker_id, msg.order_id, msg.price, 0);
            return;
        }
        if (msg.side == SIDE_BID) {
            match_buy(msg);
        } else {
            match_sell(msg);
        }
    }

    void acknowledge_tick_barrier(uint64_t tick_num, int64_t ts_ns) {
        last_activity_ns_ = ts_ns;
        pub_->publish_tick_ack(tick_num);
    }

    void publish_heartbeat() {
        pub_->publish_heartbeat();
    }

    void publish_snapshot(size_t max_levels = 10) {
        size_t count = 0;
        for (const auto& [price, lvl] : bids_) {
            if (lvl.total_qty > 0) {
                pub_->publish_tick(SIDE_BID, ACTION_ADD, price, lvl.total_qty, MSG_SNAPSHOT);
                if (++count >= max_levels) break;
            }
        }
        count = 0;
        for (const auto& [price, lvl] : asks_) {
            if (lvl.total_qty > 0) {
                pub_->publish_tick(SIDE_ASK, ACTION_ADD, price, lvl.total_qty, MSG_SNAPSHOT);
                if (++count >= max_levels) break;
            }
        }
        // End-of-Snapshot commit marker
        pub_->publish_tick(SIDE_BID, ACTION_DELETE, 0, 0, MSG_SNAPSHOT);
    }

private:
    std::unique_ptr<SessionPublisher> pub_;
    int64_t  last_activity_ns_;
    uint64_t orders_processed_;
    std::map<int64_t, PriceLevel, std::greater<int64_t>> bids_;
    std::map<int64_t, PriceLevel, std::less<int64_t>>    asks_;
    std::unordered_map<uint64_t, OrderLocator>           order_index_;

    void emit_level_delta(uint8_t side, int64_t price, uint64_t new_qty, bool existed) {
        if (new_qty == 0) {
            if (existed) pub_->publish_tick(side, ACTION_DELETE, price, 0);
        } else if (!existed) {
            pub_->publish_tick(side, ACTION_ADD, price, new_qty);
        } else {
            pub_->publish_tick(side, ACTION_UPDATE, price, new_qty);
        }
    }

    void match_buy(const OrderMsg& msg) {
        uint64_t rem = msg.qty;

        while (rem > 0 && !asks_.empty()) {
            auto best_it = asks_.begin();
            int64_t ask_price = best_it->first;
            if (ask_price > msg.price) break;

            PriceLevel& lvl = best_it->second;
            while (rem > 0 && !lvl.orders.empty()) {
                RestingOrder& maker = lvl.orders.front();
                uint64_t fill_qty = (rem < maker.qty) ? rem : maker.qty;

                rem           -= fill_qty;
                maker.qty     -= fill_qty;
                lvl.total_qty -= fill_qty;

                uint8_t maker_status = (maker.qty == 0) ? EXEC_FILLED : EXEC_PARTIAL;
                pub_->publish_exec(maker_status, SIDE_ASK, maker.broker_id,
                                   maker.order_id, ask_price, fill_qty);

                uint8_t taker_status = (rem == 0) ? EXEC_FILLED : EXEC_PARTIAL;
                pub_->publish_exec(taker_status, SIDE_BID, msg.broker_id,
                                   msg.order_id, ask_price, fill_qty);

                if (maker.qty == 0) {
                    order_index_.erase(maker.order_id);
                    lvl.orders.pop_front();
                }
            }

            uint64_t remaining_lvl_qty = lvl.total_qty;
            if (lvl.orders.empty()) {
                asks_.erase(best_it);
            }
            emit_level_delta(SIDE_ASK, ask_price, remaining_lvl_qty, true);
        }

        if (rem > 0) {
            if (msg.order_type == ORDER_IOC) {
                pub_->publish_exec(EXEC_CANCELED, SIDE_BID, msg.broker_id, msg.order_id, msg.price, 0);
            } else {
                auto& lvl = bids_[msg.price];
                bool existed = (lvl.total_qty > 0);
                auto order_it = lvl.orders.insert(
                    lvl.orders.end(),
                    RestingOrder{msg.order_id, msg.broker_id, msg.price, rem, SIDE_BID});
                lvl.total_qty += rem;
                order_index_[msg.order_id] = OrderLocator{SIDE_BID, msg.price, order_it};

                if (rem == msg.qty) {
                    pub_->publish_exec(EXEC_NEW, SIDE_BID, msg.broker_id, msg.order_id, msg.price, 0);
                }
                emit_level_delta(SIDE_BID, msg.price, lvl.total_qty, existed);
            }
        }
    }

    void match_sell(const OrderMsg& msg) {
        uint64_t rem = msg.qty;

        while (rem > 0 && !bids_.empty()) {
            auto best_it = bids_.begin();
            int64_t bid_price = best_it->first;
            if (bid_price < msg.price) break;

            PriceLevel& lvl = best_it->second;
            while (rem > 0 && !lvl.orders.empty()) {
                RestingOrder& maker = lvl.orders.front();
                uint64_t fill_qty = (rem < maker.qty) ? rem : maker.qty;

                rem           -= fill_qty;
                maker.qty     -= fill_qty;
                lvl.total_qty -= fill_qty;

                uint8_t maker_status = (maker.qty == 0) ? EXEC_FILLED : EXEC_PARTIAL;
                pub_->publish_exec(maker_status, SIDE_BID, maker.broker_id,
                                   maker.order_id, bid_price, fill_qty);

                uint8_t taker_status = (rem == 0) ? EXEC_FILLED : EXEC_PARTIAL;
                pub_->publish_exec(taker_status, SIDE_ASK, msg.broker_id,
                                   msg.order_id, bid_price, fill_qty);

                if (maker.qty == 0) {
                    order_index_.erase(maker.order_id);
                    lvl.orders.pop_front();
                }
            }

            uint64_t remaining_lvl_qty = lvl.total_qty;
            if (lvl.orders.empty()) {
                bids_.erase(best_it);
            }
            emit_level_delta(SIDE_BID, bid_price, remaining_lvl_qty, true);
        }

        if (rem > 0) {
            if (msg.order_type == ORDER_IOC) {
                pub_->publish_exec(EXEC_CANCELED, SIDE_ASK, msg.broker_id, msg.order_id, msg.price, 0);
            } else {
                auto& lvl = asks_[msg.price];
                bool existed = (lvl.total_qty > 0);
                auto order_it = lvl.orders.insert(
                    lvl.orders.end(),
                    RestingOrder{msg.order_id, msg.broker_id, msg.price, rem, SIDE_ASK});
                lvl.total_qty += rem;
                order_index_[msg.order_id] = OrderLocator{SIDE_ASK, msg.price, order_it};

                if (rem == msg.qty) {
                    pub_->publish_exec(EXEC_NEW, SIDE_ASK, msg.broker_id, msg.order_id, msg.price, 0);
                }
                emit_level_delta(SIDE_ASK, msg.price, lvl.total_qty, existed);
            }
        }
    }

    // Strict O(1) order cancellation using stored std::list iterator
    void cancel_order(uint32_t broker_id, uint64_t order_id) {
        auto idx_it = order_index_.find(order_id);
        if (idx_it == order_index_.end()) return;

        OrderLocator loc = idx_it->second;
        if (broker_id != 0 && loc.it->broker_id != broker_id) {
            return;
        }
        uint32_t owner_broker_id = loc.it->broker_id;
        uint64_t canceled_qty    = loc.it->qty;
        order_index_.erase(idx_it);

        if (loc.side == SIDE_BID) {
            auto lvl_it = bids_.find(loc.price);
            if (lvl_it == bids_.end()) return;
            PriceLevel& lvl = lvl_it->second;
            lvl.total_qty -= canceled_qty;
            lvl.orders.erase(loc.it);
            uint64_t rem_qty = lvl.total_qty;
            if (lvl.orders.empty()) bids_.erase(lvl_it);
            emit_level_delta(SIDE_BID, loc.price, rem_qty, true);
        } else {
            auto lvl_it = asks_.find(loc.price);
            if (lvl_it == asks_.end()) return;
            PriceLevel& lvl = lvl_it->second;
            lvl.total_qty -= canceled_qty;
            lvl.orders.erase(loc.it);
            uint64_t rem_qty = lvl.total_qty;
            if (lvl.orders.empty()) asks_.erase(lvl_it);
            emit_level_delta(SIDE_ASK, loc.price, rem_qty, true);
        }

        pub_->publish_exec(EXEC_CANCELED, loc.side, owner_broker_id, order_id, loc.price, 0);
    }
};

static void dispatch_order_msg(
    socket_t sock,
    uint8_t venue_id,
    const OrderMsg& msg,
    const sockaddr_in& sender_addr,
    int64_t t_now,
    std::unordered_map<uint64_t, MatchingEngine>& sessions
) {
    if (msg.msg_type == MSG_INIT_SESSION) {
        uint16_t tick_port = static_cast<uint16_t>(msg.price);
        uint16_t exec_port = static_cast<uint16_t>(msg.qty);
        auto pub = std::make_unique<SessionPublisher>(
            sock, venue_id, msg.session_id, sender_addr, tick_port, exec_port);
        sessions.insert_or_assign(msg.session_id, MatchingEngine(std::move(pub)));
        std::cout << "[Venue " << static_cast<int>(venue_id)
                  << "] Initialized SessionID=" << msg.session_id
                  << " (tickPort=" << tick_port << ", execPort=" << exec_port << ")\n";
        return;
    }

    if (msg.msg_type == MSG_DESTROY_SESSION) {
        sessions.erase(msg.session_id);
        std::cout << "[Venue " << static_cast<int>(venue_id)
                  << "] Destroyed SessionID=" << msg.session_id << "\n";
        return;
    }

    auto it = sessions.find(msg.session_id);
    if (it == sessions.end()) {
        return;
    }

    if (msg.msg_type == MSG_TICK_BARRIER) {
        // msg.order_id carries tick_num; msg.qty carries cumulative expected_orders for this session
        const uint64_t tick_num = msg.order_id;
        const uint64_t expected_orders = msg.qty;
        const int64_t  deadline_ns = t_now + 5'000'000LL; // 5ms bounded drain

        while (it->second.orders_processed() < expected_orders && now_ns() < deadline_ns) {
            fd_set rfds;
            FD_ZERO(&rfds);
            FD_SET(sock, &rfds);
            timeval tv{0, 100}; // 100us poll
            int ready = select(static_cast<int>(sock) + 1, &rfds, nullptr, nullptr, &tv);
            if (ready <= 0) {
                continue;
            }
            alignas(64) char drain_buf[64];
            sockaddr_in drain_sender{};
            socklen_t drain_len = sizeof(drain_sender);
            int dn = recvfrom(sock, drain_buf, sizeof(drain_buf), 0,
                              reinterpret_cast<sockaddr*>(&drain_sender), &drain_len);
            if (dn == static_cast<int>(sizeof(OrderMsg))) {
                OrderMsg next_msg{};
                std::memcpy(&next_msg, drain_buf, sizeof(OrderMsg));
                if (next_msg.msg_type != MSG_TICK_BARRIER) {
                    dispatch_order_msg(sock, venue_id, next_msg, drain_sender, now_ns(), sessions);
                }
            }
        }

        it->second.acknowledge_tick_barrier(tick_num, now_ns());
        return;
    }

    it->second.process(msg, t_now);
}

int main(int argc, char* argv[]) {
    uint8_t  venue_id   = (argc > 1) ? static_cast<uint8_t>(std::atoi(argv[1])) : 1;
    uint16_t order_port = (argc > 2) ? static_cast<uint16_t>(std::atoi(argv[2])) : 9101;

#ifdef _WIN32
    WSADATA wsa{};
    if (WSAStartup(MAKEWORD(2, 2), &wsa) != 0) {
        std::cerr << "WSAStartup failed\n";
        return 1;
    }
#endif

    socket_t sock = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
    if (sock == kInvalidSocket) {
        std::cerr << "socket() failed\n";
#ifdef _WIN32
        WSACleanup();
#endif
        return 1;
    }

#ifdef _WIN32
    BOOL new_behavior = FALSE;
    DWORD bytes_returned = 0;
    WSAIoctl(sock, SIO_UDP_CONNRESET, &new_behavior, sizeof(new_behavior),
             nullptr, 0, &bytes_returned, nullptr, nullptr);
#endif

    int buf_sz = 4 * 1024 * 1024;
    setsockopt(sock, SOL_SOCKET, SO_RCVBUF, reinterpret_cast<const char*>(&buf_sz), sizeof(buf_sz));
    setsockopt(sock, SOL_SOCKET, SO_SNDBUF, reinterpret_cast<const char*>(&buf_sz), sizeof(buf_sz));

#ifdef _WIN32
    DWORD timeout_ms = 1;
    setsockopt(sock, SOL_SOCKET, SO_RCVTIMEO, reinterpret_cast<const char*>(&timeout_ms), sizeof(timeout_ms));
#else
    timeval tv{0, 1000}; // 1ms
    setsockopt(sock, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
#endif

    sockaddr_in bind_addr{};
    bind_addr.sin_family      = AF_INET;
    bind_addr.sin_addr.s_addr = INADDR_ANY;
    bind_addr.sin_port        = htons(order_port);

    if (bind(sock, reinterpret_cast<sockaddr*>(&bind_addr), sizeof(bind_addr)) < 0) {
        std::cerr << "bind() failed on port " << order_port << "\n";
        close_socket(sock);
#ifdef _WIN32
        WSACleanup();
#endif
        return 1;
    }

    std::cout << "[C++20 Persistent Venue " << static_cast<int>(venue_id)
              << "] Multi-Tenant Matching Server listening on 0.0.0.0:" << order_port << "\n";

    std::unordered_map<uint64_t, MatchingEngine> sessions;
    alignas(64) char recv_buf[64];
    sockaddr_in sender_addr{};

    int64_t last_hb_ns   = now_ns();
    int64_t last_snap_ns = last_hb_ns;
    int64_t last_reap_ns = last_hb_ns;

    while (true) {
        socklen_t sender_len = sizeof(sender_addr);
        int n = recvfrom(sock, recv_buf, sizeof(recv_buf), 0,
                         reinterpret_cast<sockaddr*>(&sender_addr), &sender_len);
        int64_t t_now = now_ns();

        if (n == static_cast<int>(sizeof(OrderMsg))) {
            OrderMsg msg{};
            std::memcpy(&msg, recv_buf, sizeof(OrderMsg));
            dispatch_order_msg(sock, venue_id, msg, sender_addr, t_now, sessions);
        }

        if (t_now - last_snap_ns >= 250'000'000) {
            for (auto& [sid, eng] : sessions) {
                eng.publish_snapshot(10);
            }
            last_snap_ns = t_now;
            last_hb_ns   = t_now;
        } else if (t_now - last_hb_ns >= 25'000'000) {
            for (auto& [sid, eng] : sessions) {
                eng.publish_heartbeat();
            }
            last_hb_ns = t_now;
        }

        if (t_now - last_reap_ns >= 10'000'000'000LL) {
            for (auto it = sessions.begin(); it != sessions.end(); ) {
                if (t_now - it->second.last_activity_ns() > kSessionIdleTimeoutNs) {
                    std::cout << "[Venue " << static_cast<int>(venue_id)
                              << "] Reaped stale SessionID=" << it->first << "\n";
                    it = sessions.erase(it);
                } else {
                    ++it;
                }
            }
            last_reap_ns = t_now;
        }
    }

    close_socket(sock);
#ifdef _WIN32
    WSACleanup();
#endif
    return 0;
}