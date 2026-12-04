#include <winsock2.h>
#include <ws2tcpip.h>

#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <deque>
#include <functional>
#include <iostream>
#include <map>
#include <memory>
#include <unordered_map>

#pragma comment(lib, "ws2_32.lib")

constexpr uint8_t MSG_NEW_ORDER       = 0;
constexpr uint8_t MSG_CANCEL_ORDER    = 1;
constexpr uint8_t MSG_INIT_SESSION    = 2;
constexpr uint8_t MSG_DESTROY_SESSION = 3;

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
    std::deque<RestingOrder> orders;
};

struct OrderLocator {
    uint8_t side;
    int64_t price;
};

class SessionPublisher {
public:
    SessionPublisher(SOCKET sock, uint8_t venue_id, uint64_t session_id,
                     const sockaddr_in& client_ip, uint16_t tick_port, uint16_t exec_port)
        : sock_(sock), venue_id_(venue_id), session_id_(session_id), seq_(0) {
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
        t.seq_num      = ++seq_;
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

private:
    SOCKET      sock_;
    uint8_t     venue_id_;
    uint64_t    session_id_;
    uint64_t    seq_;
    sockaddr_in tick_addr_{};
    sockaddr_in exec_addr_{};
};

class MatchingEngine {
public:
    explicit MatchingEngine(std::unique_ptr<SessionPublisher> pub)
        : pub_(std::move(pub)) {}

    void process(const OrderMsg& msg) {
        if (msg.msg_type == MSG_CANCEL_ORDER) {
            cancel_order(msg.broker_id, msg.order_id);
            return;
        }
        if (msg.qty == 0 || msg.price <= 0) {
            pub_->publish_exec(EXEC_REJECTED, msg.side, msg.broker_id, msg.order_id, msg.price, 0);
            return;
        }
        if (msg.side == SIDE_BID) {
            match_buy(msg);
        } else {
            match_sell(msg);
        }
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
                lvl.orders.push_back(RestingOrder{msg.order_id, msg.broker_id, msg.price, rem, SIDE_BID});
                lvl.total_qty += rem;
                order_index_[msg.order_id] = OrderLocator{SIDE_BID, msg.price};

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
                lvl.orders.push_back(RestingOrder{msg.order_id, msg.broker_id, msg.price, rem, SIDE_ASK});
                lvl.total_qty += rem;
                order_index_[msg.order_id] = OrderLocator{SIDE_ASK, msg.price};

                if (rem == msg.qty) {
                    pub_->publish_exec(EXEC_NEW, SIDE_ASK, msg.broker_id, msg.order_id, msg.price, 0);
                }
                emit_level_delta(SIDE_ASK, msg.price, lvl.total_qty, existed);
            }
        }
    }

    void cancel_order(uint32_t broker_id, uint64_t order_id) {
        auto idx_it = order_index_.find(order_id);
        if (idx_it == order_index_.end()) return;

        OrderLocator loc = idx_it->second;
        order_index_.erase(idx_it);

        if (loc.side == SIDE_BID) {
            auto lvl_it = bids_.find(loc.price);
            if (lvl_it == bids_.end()) return;
            PriceLevel& lvl = lvl_it->second;
            for (auto it = lvl.orders.begin(); it != lvl.orders.end(); ++it) {
                if (it->order_id == order_id) {
                    lvl.total_qty -= it->qty;
                    lvl.orders.erase(it);
                    break;
                }
            }
            uint64_t rem_qty = lvl.total_qty;
            if (lvl.orders.empty()) bids_.erase(lvl_it);
            emit_level_delta(SIDE_BID, loc.price, rem_qty, true);
        } else {
            auto lvl_it = asks_.find(loc.price);
            if (lvl_it == asks_.end()) return;
            PriceLevel& lvl = lvl_it->second;
            for (auto it = lvl.orders.begin(); it != lvl.orders.end(); ++it) {
                if (it->order_id == order_id) {
                    lvl.total_qty -= it->qty;
                    lvl.orders.erase(it);
                    break;
                }
            }
            uint64_t rem_qty = lvl.total_qty;
            if (lvl.orders.empty()) asks_.erase(lvl_it);
            emit_level_delta(SIDE_ASK, loc.price, rem_qty, true);
        }

        pub_->publish_exec(EXEC_CANCELED, loc.side, broker_id, order_id, loc.price, 0);
    }
};

int main(int argc, char* argv[]) {
    uint8_t  venue_id   = (argc > 1) ? static_cast<uint8_t>(std::atoi(argv[1])) : 1;
    uint16_t order_port = (argc > 2) ? static_cast<uint16_t>(std::atoi(argv[2])) : 9101;

    WSADATA wsa{};
    if (WSAStartup(MAKEWORD(2, 2), &wsa) != 0) {
        std::cerr << "WSAStartup failed\n";
        return 1;
    }

    SOCKET sock = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
    if (sock == INVALID_SOCKET) {
        std::cerr << "socket() failed\n";
        WSACleanup();
        return 1;
    }

    int buf_sz = 4 * 1024 * 1024;
    setsockopt(sock, SOL_SOCKET, SO_RCVBUF, reinterpret_cast<const char*>(&buf_sz), sizeof(buf_sz));
    setsockopt(sock, SOL_SOCKET, SO_SNDBUF, reinterpret_cast<const char*>(&buf_sz), sizeof(buf_sz));

    DWORD timeout_ms = 1;
    setsockopt(sock, SOL_SOCKET, SO_RCVTIMEO, reinterpret_cast<const char*>(&timeout_ms), sizeof(timeout_ms));

    sockaddr_in bind_addr{};
    bind_addr.sin_family      = AF_INET;
    bind_addr.sin_addr.s_addr = INADDR_ANY; // Accepts traffic from local or remote Go servers
    bind_addr.sin_port        = htons(order_port);

    if (bind(sock, reinterpret_cast<sockaddr*>(&bind_addr), sizeof(bind_addr)) == SOCKET_ERROR) {
        std::cerr << "bind() failed on port " << order_port << "\n";
        closesocket(sock);
        WSACleanup();
        return 1;
    }

    std::cout << "[C++20 Persistent Venue " << static_cast<int>(venue_id)
              << "] Multi-Tenant Matching Server listening on 0.0.0.0:" << order_port << "\n";

    std::unordered_map<uint64_t, MatchingEngine> sessions;
    alignas(64) char recv_buf[64];
    sockaddr_in sender_addr{};
    int sender_len = sizeof(sender_addr);

    int64_t last_hb_ns   = now_ns();
    int64_t last_snap_ns = last_hb_ns;

    while (true) {
        sender_len = sizeof(sender_addr);
        int n = recvfrom(sock, recv_buf, sizeof(recv_buf), 0,
                         reinterpret_cast<sockaddr*>(&sender_addr), &sender_len);
        if (n == static_cast<int>(sizeof(OrderMsg))) {
            OrderMsg msg{};
            std::memcpy(&msg, recv_buf, sizeof(OrderMsg));

            if (msg.msg_type == MSG_INIT_SESSION) {
                uint16_t tick_port = static_cast<uint16_t>(msg.price);
                uint16_t exec_port = static_cast<uint16_t>(msg.qty);
                auto pub = std::make_unique<SessionPublisher>(
                    sock, venue_id, msg.session_id, sender_addr, tick_port, exec_port);
                sessions.insert_or_assign(msg.session_id, MatchingEngine(std::move(pub)));
                std::cout << "[Venue " << static_cast<int>(venue_id)
                          << "] Initialized SessionID=" << msg.session_id
                          << " (tickPort=" << tick_port << ", execPort=" << exec_port << ")\n";
            } else if (msg.msg_type == MSG_DESTROY_SESSION) {
                sessions.erase(msg.session_id);
                std::cout << "[Venue " << static_cast<int>(venue_id)
                          << "] Destroyed SessionID=" << msg.session_id << "\n";
            } else {
                auto it = sessions.find(msg.session_id);
                if (it != sessions.end()) {
                    it->second.process(msg);
                }
            }
        }

        int64_t t_now = now_ns();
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
    }

    closesocket(sock);
    WSACleanup();
    return 0;
}