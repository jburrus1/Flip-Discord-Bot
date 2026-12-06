using Backend.Data;
using Backend.Models;
using Microsoft.EntityFrameworkCore;

namespace Backend.Services;

public class AnalyticsService
{
    private readonly DiscordDbContext _dbContext;

    public AnalyticsService(DiscordDbContext dbContext)
    {
        _dbContext = dbContext;
    }
    
    public async Task<List<MessagesActivity>> GetMessagesActivityAsync(string serverId, DateTime start, DateTime end, string interval,
        TimeZoneInfo? timeZone = null)
    {
        var query = _dbContext.Messages.Where(m =>
            m.Channel.ServerId == serverId && m.Timestamp >= start && m.Timestamp < end);
        if (interval == "day" && timeZone is not null)
        {
            var ianaId = TimeZoneInfo.TryConvertWindowsIdToIanaId(timeZone.Id, out var convertedId)
                ? convertedId
                : timeZone.Id;
            var counts = await query
                .GroupBy(m => TimeZoneInfo.ConvertTimeBySystemTimeZoneId(m.Timestamp.UtcDateTime, ianaId).Date)
                .Select(g => new MessagesActivity(g.Key, g.Count()))
                .ToListAsync();

            if (start >= end)
            {
                return counts;
            }

            var firstDay = TimeZoneInfo.ConvertTimeFromUtc(start, timeZone).Date;
            var lastDay = TimeZoneInfo.ConvertTimeFromUtc(end.AddTicks(-1), timeZone).Date;
            return FillMissingIntervals(counts, firstDay, lastDay.AddDays(1), interval);
        }

        var activities = new List<MessagesActivity>();
        var minuteOffset = interval == "hour" && timeZone is not null ? start.Minute : 0;
        if (interval == "day")
        {
            var grouped = query.GroupBy(m => m.Timestamp.Date);
            var messageActivities = grouped
                .OrderBy(g => g.Key.Year)
                .ThenBy(g => g.Key.Month)
                .ThenBy(g => g.Key.Day).Select(g => new MessagesActivity(g.Key, g.Count()));
            activities = await messageActivities.ToListAsync();
        }
        else if(interval == "hour")
        {
            var counts = await query.Select(m => m.Timestamp.UtcDateTime.AddMinutes(-minuteOffset))
                .GroupBy(timestamp => new { timestamp.Year, timestamp.Month, timestamp.Day, timestamp.Hour })
                .Select(g => new { g.Key, Count = g.Count() })
                .ToListAsync();

            activities = counts.Select(bucket => new MessagesActivity(
                    new DateTime(bucket.Key.Year, bucket.Key.Month, bucket.Key.Day, bucket.Key.Hour,
                        minuteOffset, 0, DateTimeKind.Utc),
                    bucket.Count))
                .ToList();
        }
        else
        {
            throw new ArgumentException("Invalid interval");
        }
        return FillMissingIntervals(activities, start, end, interval, minuteOffset);
    }
    
    public async Task<List<ChannelActivity>> GetChannelActivityAsync(string serverId, DateTime start, DateTime end)
    {
        var query = _dbContext.Messages.Where(m =>
            m.Channel.ServerId == serverId && m.Timestamp >= start && m.Timestamp < end);
        var activities = new List<ChannelActivity>();
        var grouped = query.GroupBy(m => m.Channel).Select(g =>
            new ChannelActivity(
                g.Key.Name,
                g.Key.Id,
                g.Count()));
        activities = await grouped.ToListAsync();
        return FillMissingChannels(activities);
    }

    public async Task<List<UserActivity>> GetUserActivityAsync(string serverId, DateTime start, DateTime end)
    {
        var activities = await _dbContext.Messages
            .Where(m => m.Channel.ServerId == serverId && m.Timestamp >= start && m.Timestamp < end)
            .GroupBy(m => new { m.AuthorId, m.Author.Username })
            .Select(g => new UserActivity(g.Key.Username, g.Key.AuthorId, g.Count()))
            .ToListAsync();

        var members = await _dbContext.ServerMembers
            .Where(m => m.ServerId == serverId)
            .Select(m => new UserActivity(m.User.Username, m.UserId, 0))
            .ToListAsync();

        return activities.UnionBy(members, activity => activity.Id).ToList();
    }
    
    private List<MessagesActivity> FillMissingIntervals(
        List<MessagesActivity> activities,
        DateTime start,
        DateTime end,
        string interval,
        int minuteOffset = 0)
    {
        switch (interval)
        {
            case "day":
            case "hour":
                break;
            default:
                throw new ArgumentException("Invalid interval");
        }
        var curTime = new DateTime(start.Year, start.Month, start.Day, interval == "day" ? 0 : start.Hour, minuteOffset, 0,
            start.Kind);
        var activitiesDict = activities.ToDictionary(a => a.Timestamp);
        var filled = new List<MessagesActivity>();
        while (curTime < end)
        {
            if (activitiesDict.TryGetValue(curTime, out var curActivity))
            {
                filled.Add(curActivity);
            }
            else
            {
                filled.Add(new MessagesActivity(curTime, 0));
            }
            switch (interval)
            {
                case "day":
                    curTime = curTime.AddDays(1);
                    break;
                case "hour":
                    curTime = curTime.AddHours(1);
                    break;
                default:
                    throw new ArgumentException("Invalid interval");
            }
        }

        return filled;
    }

    private List<ChannelActivity> FillMissingChannels(
        List<ChannelActivity> activities)
    {
        var activitiesDict = activities.ToDictionary(a => a.Id);
        var filled = new List<ChannelActivity>();
        foreach (var channel in _dbContext.Channels)
        {
            if (activitiesDict.TryGetValue(channel.Id, out var curActivity))
            {
                filled.Add(curActivity);
            }
            else
            {
                filled.Add(new ChannelActivity(channel.Name, channel.Id, 0));
            }
        }
        return filled;
    }
}
