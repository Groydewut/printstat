export namespace app {
	
	export class AppInfoDTO {
	    name: string;
	    version: string;
	    title: string;
	    timezone: string;
	    data_dir: string;
	    config_path: string;
	    dashboard_days: number;
	    top_limit: number;
	    jobs_page_size: number;
	    tray_enabled: boolean;
	    close_to_tray: boolean;
	    autostart: boolean;
	    collector_auto_start: boolean;
	    notifications_enabled: boolean;
	
	    static createFrom(source: any = {}) {
	        return new AppInfoDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.version = source["version"];
	        this.title = source["title"];
	        this.timezone = source["timezone"];
	        this.data_dir = source["data_dir"];
	        this.config_path = source["config_path"];
	        this.dashboard_days = source["dashboard_days"];
	        this.top_limit = source["top_limit"];
	        this.jobs_page_size = source["jobs_page_size"];
	        this.tray_enabled = source["tray_enabled"];
	        this.close_to_tray = source["close_to_tray"];
	        this.autostart = source["autostart"];
	        this.collector_auto_start = source["collector_auto_start"];
	        this.notifications_enabled = source["notifications_enabled"];
	    }
	}
	export class DailyStatDTO {
	    date: string;
	    printer_id: number;
	    total_pages: number;
	    color_pages: number;
	    bw_pages: number;
	    jobs_count: number;
	    errors_count: number;
	
	    static createFrom(source: any = {}) {
	        return new DailyStatDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.date = source["date"];
	        this.printer_id = source["printer_id"];
	        this.total_pages = source["total_pages"];
	        this.color_pages = source["color_pages"];
	        this.bw_pages = source["bw_pages"];
	        this.jobs_count = source["jobs_count"];
	        this.errors_count = source["errors_count"];
	    }
	}
	export class HourlyStatDTO {
	    hour: number;
	    total_pages: number;
	    color_pages: number;
	    bw_pages: number;
	    jobs_count: number;
	
	    static createFrom(source: any = {}) {
	        return new HourlyStatDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.hour = source["hour"];
	        this.total_pages = source["total_pages"];
	        this.color_pages = source["color_pages"];
	        this.bw_pages = source["bw_pages"];
	        this.jobs_count = source["jobs_count"];
	    }
	}
	export class JobDTO {
	    id: number;
	    job_uid: string;
	    printer_id: number;
	    printer_name: string;
	    spool_job_id?: number;
	    user_name: string;
	    document_name: string;
	    pages: number;
	    copies: number;
	    total_pages: number;
	    size_bytes: number;
	    is_color: boolean;
	    status: string;
	    duration_ms?: number;
	    machine_name: string;
	    // Go type: time
	    printed_at: any;
	    // Go type: time
	    created_at: any;
	
	    static createFrom(source: any = {}) {
	        return new JobDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.job_uid = source["job_uid"];
	        this.printer_id = source["printer_id"];
	        this.printer_name = source["printer_name"];
	        this.spool_job_id = source["spool_job_id"];
	        this.user_name = source["user_name"];
	        this.document_name = source["document_name"];
	        this.pages = source["pages"];
	        this.copies = source["copies"];
	        this.total_pages = source["total_pages"];
	        this.size_bytes = source["size_bytes"];
	        this.is_color = source["is_color"];
	        this.status = source["status"];
	        this.duration_ms = source["duration_ms"];
	        this.machine_name = source["machine_name"];
	        this.printed_at = this.convertValues(source["printed_at"], null);
	        this.created_at = this.convertValues(source["created_at"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class JobFilterDTO {
	    printer_id: number;
	    user_name: string;
	    search: string;
	    status: string;
	    from: string;
	    to: string;
	    limit: number;
	    offset: number;
	
	    static createFrom(source: any = {}) {
	        return new JobFilterDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.printer_id = source["printer_id"];
	        this.user_name = source["user_name"];
	        this.search = source["search"];
	        this.status = source["status"];
	        this.from = source["from"];
	        this.to = source["to"];
	        this.limit = source["limit"];
	        this.offset = source["offset"];
	    }
	}
	export class JobsPageDTO {
	    items: JobDTO[];
	    total: number;
	    limit: number;
	    offset: number;
	
	    static createFrom(source: any = {}) {
	        return new JobsPageDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.items = this.convertValues(source["items"], JobDTO);
	        this.total = source["total"];
	        this.limit = source["limit"];
	        this.offset = source["offset"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class OverviewDTO {
	    today_pages: number;
	    month_pages: number;
	    total_pages: number;
	    printers_total: number;
	    active_printers: number;
	    errors_24h: number;
	    avg_duration_ms: number;
	
	    static createFrom(source: any = {}) {
	        return new OverviewDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.today_pages = source["today_pages"];
	        this.month_pages = source["month_pages"];
	        this.total_pages = source["total_pages"];
	        this.printers_total = source["printers_total"];
	        this.active_printers = source["active_printers"];
	        this.errors_24h = source["errors_24h"];
	        this.avg_duration_ms = source["avg_duration_ms"];
	    }
	}
	export class PrinterDTO {
	    id: number;
	    name: string;
	    port_name: string;
	    driver_name: string;
	    is_network: boolean;
	    ip_address: string;
	    is_default: boolean;
	    current_status: string;
	    status_error_code: number;
	    toner_level?: number;
	    // Go type: time
	    last_seen_at?: any;
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	
	    static createFrom(source: any = {}) {
	        return new PrinterDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.port_name = source["port_name"];
	        this.driver_name = source["driver_name"];
	        this.is_network = source["is_network"];
	        this.ip_address = source["ip_address"];
	        this.is_default = source["is_default"];
	        this.current_status = source["current_status"];
	        this.status_error_code = source["status_error_code"];
	        this.toner_level = source["toner_level"];
	        this.last_seen_at = this.convertValues(source["last_seen_at"], null);
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class PrinterStatDTO {
	    printer_id: number;
	    printer_name: string;
	    pages: number;
	    color_pages: number;
	    jobs_count: number;
	
	    static createFrom(source: any = {}) {
	        return new PrinterStatDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.printer_id = source["printer_id"];
	        this.printer_name = source["printer_name"];
	        this.pages = source["pages"];
	        this.color_pages = source["color_pages"];
	        this.jobs_count = source["jobs_count"];
	    }
	}
	export class SettingsDTO {
	    autostart: boolean;
	    autostart_supported: boolean;
	    tray_enabled: boolean;
	    start_minimized: boolean;
	    close_to_tray: boolean;
	    notifications_enabled: boolean;
	    collector_auto_start: boolean;
	    data_dir: string;
	    config_path: string;
	    log_file: string;
	    db_driver: string;
	    db_target: string;
	    restart_required: boolean;
	
	    static createFrom(source: any = {}) {
	        return new SettingsDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.autostart = source["autostart"];
	        this.autostart_supported = source["autostart_supported"];
	        this.tray_enabled = source["tray_enabled"];
	        this.start_minimized = source["start_minimized"];
	        this.close_to_tray = source["close_to_tray"];
	        this.notifications_enabled = source["notifications_enabled"];
	        this.collector_auto_start = source["collector_auto_start"];
	        this.data_dir = source["data_dir"];
	        this.config_path = source["config_path"];
	        this.log_file = source["log_file"];
	        this.db_driver = source["db_driver"];
	        this.db_target = source["db_target"];
	        this.restart_required = source["restart_required"];
	    }
	}
	export class SettingsUpdateDTO {
	    autostart: boolean;
	    tray_enabled: boolean;
	    start_minimized: boolean;
	    close_to_tray: boolean;
	    notifications_enabled: boolean;
	    collector_auto_start: boolean;
	
	    static createFrom(source: any = {}) {
	        return new SettingsUpdateDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.autostart = source["autostart"];
	        this.tray_enabled = source["tray_enabled"];
	        this.start_minimized = source["start_minimized"];
	        this.close_to_tray = source["close_to_tray"];
	        this.notifications_enabled = source["notifications_enabled"];
	        this.collector_auto_start = source["collector_auto_start"];
	    }
	}
	export class StatusDTO {
	    monitoring: boolean;
	    monitoring_available: boolean;
	    service_running: boolean;
	    db_ready: boolean;
	    pending_queued: number;
	    pending_printers: number;
	    spilled: number;
	    dropped: number;
	    spill_pending_bytes: number;
	    event_log_channel: string;
	    event_log_enabled: boolean;
	    event_log_known: boolean;
	    event_log_auto_enable: boolean;
	    event_log_subscribed: boolean;
	    event_log_error: string;
	
	    static createFrom(source: any = {}) {
	        return new StatusDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.monitoring = source["monitoring"];
	        this.monitoring_available = source["monitoring_available"];
	        this.service_running = source["service_running"];
	        this.db_ready = source["db_ready"];
	        this.pending_queued = source["pending_queued"];
	        this.pending_printers = source["pending_printers"];
	        this.spilled = source["spilled"];
	        this.dropped = source["dropped"];
	        this.spill_pending_bytes = source["spill_pending_bytes"];
	        this.event_log_channel = source["event_log_channel"];
	        this.event_log_enabled = source["event_log_enabled"];
	        this.event_log_known = source["event_log_known"];
	        this.event_log_auto_enable = source["event_log_auto_enable"];
	        this.event_log_subscribed = source["event_log_subscribed"];
	        this.event_log_error = source["event_log_error"];
	    }
	}
	export class UserStatDTO {
	    user_name: string;
	    pages: number;
	    color_pages: number;
	    jobs_count: number;
	
	    static createFrom(source: any = {}) {
	        return new UserStatDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.user_name = source["user_name"];
	        this.pages = source["pages"];
	        this.color_pages = source["color_pages"];
	        this.jobs_count = source["jobs_count"];
	    }
	}

}

